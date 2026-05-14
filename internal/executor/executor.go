package executor

import (
	"bufio"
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
	if err := e.cloneOrPull(exec.RepoURL, repoPath, exec.BaseBranch, exec.ID); err != nil {
		e.fail(exec.ID, err)
		return
	}

	if err := e.checkoutBranch(repoPath, exec.BaseBranch, exec.FeatureBranch, exec.ID); err != nil {
		e.fail(exec.ID, err)
		return
	}

	if err := e.writeRepoEnv(repoPath); err != nil {
		e.fail(exec.ID, err)
		return
	}

	e.store.UpdateStatus(exec.ID, model.StatusRunning)
	if err := e.runClaude(repoPath, exec.ID, buildPrompt(exec)); err != nil {
		e.fail(exec.ID, err)
		return
	}

	e.store.UpdateStatus(exec.ID, model.StatusDone)
}

func (e *Executor) cloneOrPull(repoURL, repoPath, baseBranch, execID string) error {
	var cmd *exec.Cmd
	if _, err := os.Stat(filepath.Join(repoPath, ".git")); os.IsNotExist(err) {
		if err := os.MkdirAll(e.workspacesDir, 0o755); err != nil {
			return err
		}
		cmd = exec.Command("git", "clone", "--branch", baseBranch, repoURL, repoPath)
	} else {
		cmd = exec.Command("git", "-C", repoPath, "fetch", "origin")
	}
	cmd.Env = append(os.Environ(), "GIT_SSH_COMMAND=ssh -o BatchMode=yes -o StrictHostKeyChecking=accept-new")
	return e.streamCmd(cmd, execID)
}

func (e *Executor) checkoutBranch(repoPath, baseBranch, featureBranch, execID string) error {
	if err := e.streamCmd(exec.Command("git", "-C", repoPath, "checkout", baseBranch), execID); err != nil {
		return err
	}
	// Reset to latest origin to ensure we're up to date after fetch
	if err := e.streamCmd(exec.Command("git", "-C", repoPath, "reset", "--hard", "origin/"+baseBranch), execID); err != nil {
		return err
	}
	return e.streamCmd(exec.Command("git", "-C", repoPath, "checkout", "-B", featureBranch), execID)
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

func buildPrompt(e *model.Execution) string {
	var b strings.Builder

	b.WriteString("You are running in a fully automated, non-interactive mode. ")
	b.WriteString("Do not ask for confirmation at any step — proceed through all phases automatically.\n\n")

	fmt.Fprintf(&b, "The feature branch `%s` has already been created and checked out. Do NOT run `git checkout -b`.\n\n", e.FeatureBranch)

	b.WriteString("Credentials are in `config/.env`. Read them with:\n")
	b.WriteString("```bash\n")
	b.WriteString("grep -E \"^JIRA_URL=\" config/.env | cut -d= -f2-\n")
	b.WriteString("grep -E \"^JIRA_EMAIL=\" config/.env | cut -d= -f2-\n")
	b.WriteString("grep -E \"^JIRA_API_TOKEN=\" config/.env | cut -d= -f2-\n")
	b.WriteString("```\n\n")

	// Phase 1 — Starting comment
	fmt.Fprintf(&b, "## Phase 1 — Post starting comment to Jira ticket %s\n\n", e.TicketID)
	b.WriteString("Check if `.claude/commands/mark-as-start.md` exists in this repo.\n")
	b.WriteString("- If it exists: read and follow the instructions in that file exactly.\n")
	fmt.Fprintf(&b, "- If it does not exist: post a simple ADF \"🚀 Starting work\" comment with the current timestamp to `$JIRA_URL/rest/api/3/issue/%s/comment` using basic auth.\n\n", e.TicketID)

	// Phase 2 — Implement
	b.WriteString("## Phase 2 — Implement\n\n")
	fmt.Fprintf(&b, "Ticket: %s\n\n", e.TicketID)

	if len(e.Prompt.Whats) > 0 {
		b.WriteString("### What\n")
		for _, item := range e.Prompt.Whats {
			fmt.Fprintf(&b, "- %s\n", item)
		}
		b.WriteString("\n")
	}
	if len(e.Prompt.Hows) > 0 {
		b.WriteString("### How\n")
		for _, item := range e.Prompt.Hows {
			fmt.Fprintf(&b, "- %s\n", item)
		}
		b.WriteString("\n")
	}
	if len(e.Prompt.Acceptances) > 0 {
		b.WriteString("### Acceptance Criteria\n")
		for _, item := range e.Prompt.Acceptances {
			fmt.Fprintf(&b, "- %s\n", item)
		}
		b.WriteString("\n")
	}

	b.WriteString("Before writing any code, read `CLAUDE.md` and all files inside `.claude/rules/` in the root of this repo. Follow all patterns, conventions, and rules defined there.\n\n")

	// Phase 3 — Verify
	b.WriteString("## Phase 3 — Verify\n\n")
	b.WriteString("```bash\ngo build ./...\n```\nFix any compile errors before continuing.\n\n")

	// Phase 4 — Commit
	b.WriteString("## Phase 4 — Commit\n\n")
	b.WriteString("Run `git status`, `git diff`, `git log --oneline -10` in parallel.\n")
	b.WriteString("Stage all changes with `git add -A` if nothing is staged.\n")
	b.WriteString("Commit format: `<type>(<scope>): <short description>` — under 72 characters.\n")
	b.WriteString("Always append: `Co-Authored-By: Claude Sonnet 4.6 <noreply@anthropic.com>`\n\n")

	// Phase 5 — Push
	b.WriteString("## Phase 5 — Push\n\n")
	b.WriteString("Do NOT push if branch is `main` or `master`.\n")
	fmt.Fprintf(&b, "```bash\ngit push -u origin %s\n```\n\n", e.FeatureBranch)

	// Phase 6 — Open PR
	b.WriteString("## Phase 6 — Open PR\n\n")
	fmt.Fprintf(&b, "Create a PR from `%s` into `%s` using `gh pr create`.\n", e.FeatureBranch, e.BaseBranch)
	b.WriteString("PR body must include:\n")
	b.WriteString("- `## Summary` — 1-3 bullets of what changed and why\n")
	b.WriteString("- `## Test plan` — checklist of test scenarios\n")
	b.WriteString("- `🤖 Generated with [Claude Code](https://claude.com/claude-code)`\n\n")
	b.WriteString("Save the PR URL for the next phase.\n\n")

	// Phase 7 — Done comment
	fmt.Fprintf(&b, "## Phase 7 — Post done comment to Jira ticket %s\n\n", e.TicketID)
	b.WriteString("Check if `.claude/commands/mark-as-done.md` exists in this repo.\n")
	b.WriteString("- If it exists: read and follow the instructions in that file exactly, using the PR URL from Phase 6.\n")
	fmt.Fprintf(&b, "- If it does not exist: post an ADF comment to `$JIRA_URL/rest/api/3/issue/%s/comment` with: timestamp, branch link, summary of changes, commits list, PR URL, and 3–5 QA test steps inferred from the diff. Use proper ADF nodes — do NOT use wiki markup.\n\n", e.TicketID)

	// Phase 8 — Transition
	fmt.Fprintf(&b, "## Phase 8 — Transition ticket %s\n\n", e.TicketID)
	fmt.Fprintf(&b, "Fetch transitions from `$JIRA_URL/rest/api/3/issue/%s/transitions`.\n", e.TicketID)
	b.WriteString("Automatically pick the transition named \"In Review\" if available, otherwise pick the first non-current transition.\n")
	b.WriteString("POST the transition. Skip silently if no transitions are available.\n\n")

	b.WriteString("## Cleanup\n\n")
	b.WriteString("```bash\nrm -f /tmp/jira_*.json\n```\n")

	return b.String()
}

func repoName(repoURL string) string {
	base := filepath.Base(repoURL)
	return strings.TrimSuffix(base, ".git")
}
