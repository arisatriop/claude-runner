package executor

import (
	_ "embed"
	"fmt"
	"strings"

	"github.com/arisatriop/claude-runner/internal/model"
)

//go:embed templates/runner-ship.md
var runnerShipTemplate string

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
