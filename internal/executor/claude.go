package executor

import (
	"context"
	"os"
	"os/exec"
	"syscall"

	"github.com/arisatriop/claude-runner/internal/forge"
)

// runClaude spawns the claude CLI in repoPath with the rendered prompt and
// streams its stream-json output to the run's log. The process is placed in its
// own group so the whole tree can be reaped (see streamClaude). f, when non-nil,
// is used to detect the opened PR URL in the run's output.
func (e *Executor) runClaude(ctx context.Context, f forge.Forge, repoPath, execID, prompt string) error {
	args := []string{"--print", "--dangerously-skip-permissions", "--verbose", "--output-format", "stream-json"}
	// Pin the model when configured (CLAUDE_MODEL takes precedence over
	// ANTHROPIC_MODEL, resolved in config); otherwise fall back to the claude
	// CLI's default.
	if e.cfg.ClaudeModel != "" {
		args = append(args, "--model", e.cfg.ClaudeModel)
	}
	args = append(args, prompt)

	cmd := exec.Command("claude", args...)
	cmd.Dir = repoPath
	cmd.Env = append(os.Environ(), "GH_TOKEN="+e.cfg.GitHubToken)
	// Put claude and every process it spawns in a dedicated process group so we
	// can kill the whole tree at the end — orphaned children must never linger
	// or keep claude's stdout/stderr pipes open.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	return e.streamClaude(ctx, f, cmd, execID)
}
