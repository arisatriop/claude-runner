package executor

import (
	"bufio"
	_ "embed"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/arisatriop/claude-runner/internal/model"
	"github.com/arisatriop/claude-runner/internal/store"
)

var prURLRe = regexp.MustCompile(`https://github\.com/[^\s]+/pull/\d+`)

//go:embed templates/runner-ship.md
var runnerShipTemplate string

type Executor struct {
	workspacesDir string
	store         *store.Store
}

func New(s *store.Store) *Executor {
	dir := os.Getenv("WORKSPACES_DIR")
	if dir == "" {
		dir = "~/workspaces"
	}
	if strings.HasPrefix(dir, "~/") {
		home, _ := os.UserHomeDir()
		dir = filepath.Join(home, dir[2:])
	}
	return &Executor{workspacesDir: dir, store: s}
}

func (e *Executor) Run(exec *model.Execution) {
	repoName := repoName(exec.RepoURL)
	repoPath := filepath.Join(e.workspacesDir, repoName)

	e.store.UpdateStatus(exec.ID, model.StatusCloning)
	if err := e.cloneOrPull(exec.RepoURL, repoPath, exec.OriginBranch, exec.ID); err != nil {
		e.fail(exec.ID, err)
		return
	}

	if err := e.checkoutOriginBranch(repoPath, exec.OriginBranch, exec.ID); err != nil {
		e.fail(exec.ID, err)
		return
	}

	if err := e.writeRepoEnv(repoPath); err != nil {
		e.fail(exec.ID, err)
		return
	}

	e.store.UpdateStatus(exec.ID, model.StatusRunning)
	if err := e.runClaude(repoPath, exec.ID, buildPrompt(exec, repoPath)); err != nil {
		e.fail(exec.ID, err)
		return
	}

	e.store.UpdateStatus(exec.ID, model.StatusDone)
}

// buildPrompt renders templates/runner-ship.md with the execution's inputs.
// Placeholders: {{TICKET_ID}}, {{REPO_URL}}, {{WORKSPACE_DIR}},
// {{FEATURE_BRANCH}}, {{ORIGIN_BRANCH}}, {{WHATS}}, {{HOWS}}, {{ACCEPTANCES}}.
// Whats/Hows/Acceptances are formatted as bullet lists; empty sections render
// as "_(none provided)_" so the downstream Claude run still receives valid
// Markdown. workspaceDir is the absolute path of the cloned checkout (also
// the cwd of the spawned `claude` process).
func buildPrompt(e *model.Execution, workspaceDir string) string {
	bullets := func(items []string) string {
		var b strings.Builder
		for _, item := range items {
			s := strings.TrimSpace(item)
			if s == "" {
				continue
			}
			fmt.Fprintf(&b, "- %s\n", s)
		}
		out := strings.TrimRight(b.String(), "\n")
		if out == "" {
			return "_(none provided)_"
		}
		return out
	}

	replacer := strings.NewReplacer(
		"{{TICKET_ID}}", e.TicketID,
		"{{REPO_URL}}", e.RepoURL,
		"{{WORKSPACE_DIR}}", workspaceDir,
		"{{FEATURE_BRANCH}}", e.FeatureBranch,
		"{{ORIGIN_BRANCH}}", e.OriginBranch,
		"{{WHATS}}", bullets(e.Prompt.Whats),
		"{{HOWS}}", bullets(e.Prompt.Hows),
		"{{ACCEPTANCES}}", bullets(e.Prompt.Acceptances),
	)
	return replacer.Replace(runnerShipTemplate)
}

func (e *Executor) cloneOrPull(repoURL, repoPath, baseBranch, execID string) error {
	var cmd *exec.Cmd
	if _, err := os.Stat(filepath.Join(repoPath, ".git")); os.IsNotExist(err) {
		if err := os.MkdirAll(e.workspacesDir, 0o755); err != nil {
			return err
		}
		cmd = exec.Command("git", "clone", "--branch", baseBranch, withGitHubAuth(repoURL), repoPath)
	} else {
		cmd = exec.Command("git", "-C", repoPath, "fetch", "origin")
	}
	cmd.Env = append(os.Environ(), "GIT_SSH_COMMAND=ssh -o BatchMode=yes -o StrictHostKeyChecking=accept-new")
	return e.streamCmd(cmd, execID)
}

// withGitHubAuth rewrites a GitHub repo URL into an authenticated HTTPS form
// (`https://x-access-token:$GITHUB_TOKEN@github.com/owner/repo`) so the clone
// uses the same token that `gh` later uses for the PR. Handles all three
// common GitHub URL shapes:
//
//   - HTTPS:   https://github.com/owner/repo[.git]
//   - SCP-SSH: git@github.com:owner/repo[.git]
//   - SSH:     ssh://git@github.com/owner/repo[.git]
//
// Returns the URL unchanged when GITHUB_TOKEN is empty or the URL does not
// point at github.com.
func withGitHubAuth(repoURL string) string {
	token := os.Getenv("GITHUB_TOKEN")
	if token == "" {
		return repoURL
	}

	var path string
	switch {
	case strings.HasPrefix(repoURL, "https://github.com/"):
		path = strings.TrimPrefix(repoURL, "https://github.com/")
	case strings.HasPrefix(repoURL, "git@github.com:"):
		path = strings.TrimPrefix(repoURL, "git@github.com:")
	case strings.HasPrefix(repoURL, "ssh://git@github.com/"):
		path = strings.TrimPrefix(repoURL, "ssh://git@github.com/")
	default:
		return repoURL
	}

	return "https://x-access-token:" + token + "@github.com/" + path
}

// checkoutOriginBranch checks out the origin branch and resets it to the
// latest origin/<branch> state. The feature branch is created later by the
// claude workflow itself (see templates/runner-ship.md), so the executor only
// prepares a clean origin-branch starting point.
func (e *Executor) checkoutOriginBranch(repoPath, originBranch, execID string) error {
	if err := e.streamCmd(exec.Command("git", "-C", repoPath, "checkout", originBranch), execID); err != nil {
		return err
	}
	return e.streamCmd(exec.Command("git", "-C", repoPath, "reset", "--hard", "origin/"+originBranch), execID)
}

func (e *Executor) runClaude(repoPath, execID, prompt string) error {
	cmd := exec.Command("claude", "--print", "--dangerously-skip-permissions", "--verbose", "--output-format", "stream-json", prompt)
	cmd.Dir = repoPath
	cmd.Env = append(os.Environ(), "GH_TOKEN="+os.Getenv("GITHUB_TOKEN"))
	return e.streamClaude(cmd, execID)
}

// streamClaude parses stream-json output from claude and emits human-readable SSE events.
func (e *Executor) streamClaude(cmd *exec.Cmd, execID string) error {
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
		e.store.Publish(execID, store.LogEvent{Type: "log", Payload: line})
		if m := prURLRe.FindString(line); m != "" {
			e.store.SetPRURL(execID, m)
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

	<-done
	<-done
	return cmd.Wait()
}

func (e *Executor) streamCmd(cmd *exec.Cmd, execID string) error {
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
		e.store.Publish(execID, store.LogEvent{Type: "log", Payload: line})
	}

	done := make(chan struct{}, 2)
	scan := func(r interface{ Read([]byte) (int, error) }) {
		s := bufio.NewScanner(r)
		for s.Scan() {
			emit(s.Text())
		}
		done <- struct{}{}
	}
	go scan(stdout)
	go scan(stderr)
	<-done
	<-done

	return cmd.Wait()
}

func (e *Executor) writeRepoEnv(repoPath string) error {
	dir := filepath.Join(repoPath, "config")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	content := fmt.Sprintf(
		"JIRA_URL=%s\nJIRA_EMAIL=%s\nJIRA_API_TOKEN=%s\nGITHUB_TOKEN=%s\n",
		os.Getenv("JIRA_BASE_URL"),
		os.Getenv("JIRA_EMAIL"),
		os.Getenv("JIRA_API_TOKEN"),
		os.Getenv("GITHUB_TOKEN"),
	)
	return os.WriteFile(filepath.Join(dir, ".env"), []byte(content), 0o600)
}

func (e *Executor) fail(execID string, err error) {
	e.store.Publish(execID, store.LogEvent{Type: "log", Payload: "error: " + err.Error()})
	e.store.UpdateStatus(execID, model.StatusFailed)
}

func repoName(repoURL string) string {
	base := filepath.Base(repoURL)
	return strings.TrimSuffix(base, ".git")
}
