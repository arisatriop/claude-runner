package executor

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"os/exec"
	"strings"
	"syscall"
	"time"

	"github.com/arisatriop/claude-runner/internal/forge"
	"github.com/arisatriop/claude-runner/internal/model"
)

// streamClaude parses stream-json output from claude and emits human-readable
// log events, then reaps the whole process group. The careful ordering here
// (wait on the process concurrently with draining the pipes, kill the group,
// then drain) is what prevents a hung/orphaned child from deadlocking the run.
// f, when non-nil, detects the opened PR URL in the output.
func (e *Executor) streamClaude(ctx context.Context, f forge.Forge, cmd *exec.Cmd, execID string) error {
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		return err
	}
	if err := cmd.Start(); err != nil {
		return err
	}

	emit := func(line string) {
		e.store.Publish(execID, model.LogEvent{Type: "log", Payload: line})
		if f != nil {
			if m := f.DetectPRURL(line); m != "" {
				e.store.SetPRURL(execID, m)
			}
		}
	}

	done := make(chan struct{}, 2)

	// Parse stream-json events from stdout
	go func() {
		scanner := bufio.NewScanner(stdout)
		scanner.Buffer(make([]byte, 1024*1024), 1024*1024)
		for scanner.Scan() {
			line := scanner.Text()
			if line == "" {
				continue
			}
			var event map[string]interface{}
			if err := json.Unmarshal([]byte(line), &event); err != nil {
				emit(line)
				continue
			}
			switch event["type"] {
			case "assistant":
				if msg, ok := event["message"].(map[string]interface{}); ok {
					if content, ok := msg["content"].([]interface{}); ok {
						for _, c := range content {
							block, ok := c.(map[string]interface{})
							if !ok {
								continue
							}
							switch block["type"] {
							case "text":
								if text, ok := block["text"].(string); ok {
									for _, l := range strings.Split(strings.TrimSpace(text), "\n") {
										emit(l)
									}
								}
							case "tool_use":
								name, _ := block["name"].(string)
								input, _ := block["input"].(map[string]interface{})
								switch name {
								case "bash":
									if cmd, ok := input["command"].(string); ok {
										emit("$ " + strings.SplitN(cmd, "\n", 2)[0])
									}
								case "read", "write", "edit":
									if path, ok := input["file_path"].(string); ok {
										emit(name + ": " + path)
									}
								default:
									emit("tool: " + name)
								}
							}
						}
					}
				}
			case "result":
				if result, ok := event["result"].(string); ok {
					for _, l := range strings.Split(strings.TrimSpace(result), "\n") {
						emit(l)
					}
				}
			}
		}
		done <- struct{}{}
	}()

	// Emit stderr as-is
	go func() {
		scanner := bufio.NewScanner(stderr)
		for scanner.Scan() {
			emit(scanner.Text())
		}
		done <- struct{}{}
	}()

	// Wait for the claude process concurrently. When claude exits, cmd.Wait
	// closes the pipes, which unblocks the scanners above even if an orphaned
	// child still holds the write end open — waiting on the scanners first would
	// otherwise deadlock the run (exactly the "stuck, never ends" symptom).
	waitCh := make(chan error, 1)
	go func() { waitCh <- cmd.Wait() }()

	var waitErr error
	select {
	case waitErr = <-waitCh:
	case <-time.After(e.cfg.ClaudeTimeout):
		waitErr = fmt.Errorf("claude exceeded timeout of %s", e.cfg.ClaudeTimeout)
	case <-ctx.Done():
		// Server is shutting down (or the run was cancelled). Fall through to the
		// process-group kill below so claude and its children die promptly.
		waitErr = ctx.Err()
	}

	// Kill the entire process group to reap any stragglers claude left behind
	// (interactive/hung children, backgrounded processes). Safe to call whether
	// claude exited cleanly or we timed out.
	if cmd.Process != nil {
		_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
	}

	// Drain the scanners, now unblocked by the closed pipes / killed group.
	<-done
	<-done
	return waitErr
}
