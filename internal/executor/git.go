package executor

import (
	"bufio"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/arisatriop/claude-runner/internal/model"
)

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
		if err := os.MkdirAll(e.cfg.WorkspacesDir, 0o755); err != nil {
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

// streamCmd runs a command, streaming its combined stdout/stderr to the run's
// log, and returns the command's exit error. Used for the git steps.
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
		e.store.Publish(execID, model.LogEvent{Type: "log", Payload: line})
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
		e.cfg.JiraBaseURL,
		e.cfg.JiraEmail,
		e.cfg.JiraAPIToken,
		e.cfg.GitHubToken,
		e.cfg.DatabaseURLRO,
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

// repoName derives the working-directory name for a repo from its URL
// (the last path segment without a trailing .git).
func repoName(repoURL string) string {
	base := filepath.Base(repoURL)
	return strings.TrimSuffix(base, ".git")
}
