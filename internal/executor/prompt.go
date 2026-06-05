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
// {{FEATURE_BRANCH}}, {{ORIGIN_BRANCH}}, {{INSTRUCTION}}, {{WHATS}}, {{HOWS}},
// {{ACCEPTANCES}}. Whats/Hows/Acceptances are formatted as bullet lists; empty
// sections render as "_(none provided)_" so the downstream Claude run still
// receives valid Markdown. {{TICKET_ID}} renders as "_(none)_" when no ticket is
// supplied, which the template keys on to skip the ticket/Jira phases.
// workspaceDir is the absolute path of the cloned checkout (also the cwd of the
// spawned `claude` process).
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

	orNone := func(s string) string {
		if strings.TrimSpace(s) == "" {
			return "_(none)_"
		}
		return s
	}

	instruction := strings.TrimSpace(e.Instruction)
	if instruction == "" {
		instruction = "_(none provided)_"
	}

	replacer := strings.NewReplacer(
		"{{TICKET_ID}}", orNone(e.TicketID),
		"{{REPO_URL}}", e.RepoURL,
		"{{WORKSPACE_DIR}}", workspaceDir,
		"{{FEATURE_BRANCH}}", e.FeatureBranch,
		"{{ORIGIN_BRANCH}}", e.OriginBranch,
		"{{INSTRUCTION}}", instruction,
		"{{WHATS}}", bullets(e.Prompt.Whats),
		"{{HOWS}}", bullets(e.Prompt.Hows),
		"{{ACCEPTANCES}}", bullets(e.Prompt.Acceptances),
	)
	return replacer.Replace(runnerShipTemplate)
}
