package executor

import (
	"bufio"
	"context"
	_ "embed"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/arisatriop/claude-runner/internal/model"
	"github.com/arisatriop/claude-runner/internal/store"
)

// claudeTimeout bounds a single claude run so a hung child (e.g. an interactive
// command) can never block an execution forever. Override with CLAUDE_TIMEOUT
// (a Go duration like "45m"); defaults to 30m.
func claudeTimeout() time.Duration {
	if v := os.Getenv("CLAUDE_TIMEOUT"); v != "" {
		if d, err := time.ParseDuration(v); err == nil && d > 0 {
			return d
		}
	}
	return 30 * time.Minute
}

var prURLRe = regexp.MustCompile(`https://github\.com/[^\s]+/pull/\d+`)

//go:embed templates/runner-ship.md
var runnerShipTemplate string

type Executor struct {
	workspacesDir string
	store         *store.Store

	mu        sync.Mutex
	repoLocks map[string]*repoLock
}

// repoLock is a per-repo mutex with a reference count so the map entry can be
// pruned once no execution holds or is waiting on it (avoids unbounded growth).
type repoLock struct {
	mu   sync.Mutex
	refs int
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
	return &Executor{workspacesDir: dir, store: s, repoLocks: make(map[string]*repoLock)}
}

// lockRepo blocks until this execution holds the exclusive lock for repoPath,
// then returns the release function. Executions that share a repo working
// directory are serialized so they can never corrupt each other's checkout;
// executions on different repos run in parallel. The lock is reference-counted
// and removed from the map when the last waiter releases it.
func (e *Executor) lockRepo(repoPath string) func() {
	e.mu.Lock()
	rl, ok := e.repoLocks[repoPath]
	if !ok {
		rl = &repoLock{}
		e.repoLocks[repoPath] = rl
	}
	rl.refs++
	e.mu.Unlock()

	rl.mu.Lock()
	return func() {
		rl.mu.Unlock()
		e.mu.Lock()
		rl.refs--
		if rl.refs == 0 {
			delete(e.repoLocks, repoPath)
		}
		e.mu.Unlock()
	}
}

func (e *Executor) Run(ctx context.Context, exec *model.Execution) {
	repoName := repoName(exec.RepoURL)
	repoPath := filepath.Join(e.workspacesDir, repoName)

	// Serialize executions that share this repo's working directory. A run for
	// another repo proceeds in parallel; a second run for the same repo waits
	// here until the first releases the lock.
	unlock := e.lockRepo(repoPath)
	defer unlock()

	// A shutdown may have fired while we waited for the repo lock.
	if err := ctx.Err(); err != nil {
		e.fail(exec.ID, err)
		return
	}

	e.store.UpdateStatus(exec.ID, model.StatusCloning)
	if err := e.cloneOrPull(ctx, exec.RepoURL, repoPath, exec.OriginBranch, exec.ID); err != nil {
		e.fail(exec.ID, err)
		return
	}

	if err := e.checkoutOriginBranch(ctx, repoPath, exec.OriginBranch, exec.ID); err != nil {
		e.fail(exec.ID, err)
		return
	}

	if err := e.writeRepoEnv(repoPath); err != nil {
		e.fail(exec.ID, err)
		return
	}

	e.store.UpdateStatus(exec.ID, model.StatusRunning)
	if err := e.runClaude(ctx, repoPath, exec.ID, buildPrompt(exec, repoPath)); err != nil {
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

// gitCredentialHelper feeds the GitHub token to git from the environment, so it
// never lands in the remote URL, the command args, or .git/config. git invokes
// this shell snippet and reads $GITHUB_TOKEN at call time; the secret therefore
// stays only in the process environment. It is configured persistently on the
// repo (see cloneOrPull) so the push performed later by the claude run
// authenticates the same way.
const gitCredentialHelper = `!f() { echo "username=x-access-token"; echo "password=${GITHUB_TOKEN}"; }; f`

func (e *Executor) cloneOrPull(ctx context.Context, repoURL, repoPath, baseBranch, execID string) error {
	cloneURL, isGitHub := githubHTTPSURL(repoURL)

	var cmd *exec.Cmd
	if _, err := os.Stat(filepath.Join(repoPath, ".git")); os.IsNotExist(err) {
		if err := os.MkdirAll(e.workspacesDir, 0o755); err != nil {
			return err
		}
		args := []string{"clone", "--branch", baseBranch}
		if isGitHub {
			// Authenticate via the credential helper (token read from env at
			// call time), never by embedding it in the URL.
			args = append(args, "-c", "credential.helper="+gitCredentialHelper)
		}
		args = append(args, cloneURL, repoPath)
		cmd = exec.CommandContext(ctx, "git", args...)
	} else {
		cmd = exec.CommandContext(ctx, "git", "-C", repoPath, "fetch", "origin")
	}
	cmd.Env = append(os.Environ(), "GIT_SSH_COMMAND=ssh -o BatchMode=yes -o StrictHostKeyChecking=accept-new")
	if err := e.streamCmd(cmd, execID); err != nil {
		return err
	}

	// Persist a credential-free remote and the credential helper on the repo so
	// the later push by the claude run authenticates the same way — and so any
	// older checkout that still has a token-in-URL remote is migrated to the
	// safe form. Neither command exposes the token (the helper references
	// $GITHUB_TOKEN by name; the URL carries no credentials).
	if isGitHub {
		if err := e.streamCmd(exec.CommandContext(ctx, "git", "-C", repoPath, "remote", "set-url", "origin", cloneURL), execID); err != nil {
			return err
		}
		if err := e.streamCmd(exec.CommandContext(ctx, "git", "-C", repoPath, "config", "credential.helper", gitCredentialHelper), execID); err != nil {
			return err
		}
	}
	return nil
}

// githubHTTPSURL normalizes any supported GitHub URL shape to a clean,
// credential-free HTTPS URL and reports whether it was a GitHub URL. Non-GitHub
// URLs are returned unchanged (e.g. ssh remotes handled via GIT_SSH_COMMAND).
// Recognized shapes:
//
//   - HTTPS:   https://github.com/owner/repo[.git]
//   - SCP-SSH: git@github.com:owner/repo[.git]
//   - SSH:     ssh://git@github.com/owner/repo[.git]
func githubHTTPSURL(repoURL string) (string, bool) {
	var path string
	switch {
	case strings.HasPrefix(repoURL, "https://github.com/"):
		path = strings.TrimPrefix(repoURL, "https://github.com/")
	case strings.HasPrefix(repoURL, "git@github.com:"):
		path = strings.TrimPrefix(repoURL, "git@github.com:")
	case strings.HasPrefix(repoURL, "ssh://git@github.com/"):
		path = strings.TrimPrefix(repoURL, "ssh://git@github.com/")
	default:
		return repoURL, false
	}
	return "https://github.com/" + path, true
}

// checkoutOriginBranch checks out the origin branch and resets it to the
// latest origin/<branch> state. The feature branch is created later by the
// claude workflow itself (see templates/runner-ship.md), so the executor only
// prepares a clean origin-branch starting point.
func (e *Executor) checkoutOriginBranch(ctx context.Context, repoPath, originBranch, execID string) error {
	// Discard any leftover state from a prior (possibly failed) run so the
	// checkout can't be blocked by a dirty or untracked working tree.
	if err := e.streamCmd(exec.CommandContext(ctx, "git", "-C", repoPath, "reset", "--hard"), execID); err != nil {
		return err
	}
	if err := e.streamCmd(exec.CommandContext(ctx, "git", "-C", repoPath, "clean", "-fd"), execID); err != nil {
		return err
	}
	if err := e.streamCmd(exec.CommandContext(ctx, "git", "-C", repoPath, "checkout", originBranch), execID); err != nil {
		return err
	}
	return e.streamCmd(exec.CommandContext(ctx, "git", "-C", repoPath, "reset", "--hard", "origin/"+originBranch), execID)
}

func (e *Executor) runClaude(ctx context.Context, repoPath, execID, prompt string) error {
	args := []string{"--print", "--dangerously-skip-permissions", "--verbose", "--output-format", "stream-json"}
	// Pin the model when configured (CLAUDE_MODEL takes precedence over
	// ANTHROPIC_MODEL); otherwise fall back to the claude CLI's default.
	model := os.Getenv("CLAUDE_MODEL")
	if model == "" {
		model = os.Getenv("ANTHROPIC_MODEL")
	}
	if model != "" {
		args = append(args, "--model", model)
	}
	args = append(args, prompt)

	cmd := exec.Command("claude", args...)
	cmd.Dir = repoPath
	cmd.Env = append(os.Environ(), "GH_TOKEN="+os.Getenv("GITHUB_TOKEN"))
	// Put claude and every process it spawns in a dedicated process group so we
	// can kill the whole tree at the end — orphaned children must never linger
	// or keep claude's stdout/stderr pipes open.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	return e.streamClaude(ctx, cmd, execID)
}

// streamClaude parses stream-json output from claude and emits human-readable SSE events.
func (e *Executor) streamClaude(ctx context.Context, cmd *exec.Cmd, execID string) error {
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

	// Wait for the claude process concurrently. When claude exits, cmd.Wait
	// closes the pipes, which unblocks the scanners above even if an orphaned
	// child still holds the write end open — waiting on the scanners first would
	// otherwise deadlock the run (exactly the "stuck, never ends" symptom).
	waitCh := make(chan error, 1)
	go func() { waitCh <- cmd.Wait() }()

	var waitErr error
	select {
	case waitErr = <-waitCh:
	case <-time.After(claudeTimeout()):
		waitErr = fmt.Errorf("claude exceeded timeout of %s", claudeTimeout())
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
	// Ensure the secrets file can never be staged by the claude run's
	// `git add -A`. .git/info/exclude is a local, uncommitted ignore list, so
	// this protects the secret without touching the repo's tracked .gitignore.
	if err := appendGitExclude(repoPath, "config/.env"); err != nil {
		return err
	}
	content := fmt.Sprintf(
		"JIRA_URL=%s\nJIRA_EMAIL=%s\nJIRA_API_TOKEN=%s\nGITHUB_TOKEN=%s\nDATABASE_URL_RO=%s\n",
		os.Getenv("JIRA_BASE_URL"),
		os.Getenv("JIRA_EMAIL"),
		os.Getenv("JIRA_API_TOKEN"),
		os.Getenv("GITHUB_TOKEN"),
		os.Getenv("DATABASE_URL_RO"),
	)
	return os.WriteFile(filepath.Join(dir, ".env"), []byte(content), 0o600)
}

// appendGitExclude adds pattern to the repo's local .git/info/exclude (a
// per-clone ignore list that is never committed), idempotently. Used to keep the
// injected secrets file out of any `git add -A` the claude run performs.
func appendGitExclude(repoPath, pattern string) error {
	excludePath := filepath.Join(repoPath, ".git", "info", "exclude")
	existing, err := os.ReadFile(excludePath)
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	for _, line := range strings.Split(string(existing), "\n") {
		if strings.TrimSpace(line) == pattern {
			return nil
		}
	}
	if err := os.MkdirAll(filepath.Dir(excludePath), 0o755); err != nil {
		return err
	}
	f, err := os.OpenFile(excludePath, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	defer f.Close()
	_, err = f.WriteString(pattern + "\n")
	return err
}

func (e *Executor) fail(execID string, err error) {
	e.store.Publish(execID, store.LogEvent{Type: "log", Payload: "error: " + err.Error()})
	e.store.UpdateStatus(execID, model.StatusFailed)
}

func repoName(repoURL string) string {
	base := filepath.Base(repoURL)
	return strings.TrimSuffix(base, ".git")
}
