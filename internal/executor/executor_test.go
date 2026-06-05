package executor

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/arisatriop/claude-runner/internal/forge"
	"github.com/arisatriop/claude-runner/internal/model"
)

func TestRepoName(t *testing.T) {
	tests := []struct {
		name    string
		repoURL string
		want    string
	}{
		{"https with .git", "https://github.com/owner/repo.git", "repo"},
		{"https without .git", "https://github.com/owner/repo", "repo"},
		{"scp-style ssh", "git@github.com:owner/repo.git", "repo"},
		{"ssh url", "ssh://git@github.com/owner/repo.git", "repo"},
		{"trailing path only", "owner/repo", "repo"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := repoName(tt.repoURL); got != tt.want {
				t.Errorf("repoName(%q) = %q, want %q", tt.repoURL, got, tt.want)
			}
		})
	}
}

func TestAppendGitExclude(t *testing.T) {
	repo := t.TempDir()
	if err := os.MkdirAll(filepath.Join(repo, ".git", "info"), 0o755); err != nil {
		t.Fatal(err)
	}

	if err := appendGitExclude(repo, "config/.env"); err != nil {
		t.Fatalf("first append: %v", err)
	}
	// Idempotent: a second call must not duplicate the pattern.
	if err := appendGitExclude(repo, "config/.env"); err != nil {
		t.Fatalf("second append: %v", err)
	}

	data, err := os.ReadFile(filepath.Join(repo, ".git", "info", "exclude"))
	if err != nil {
		t.Fatal(err)
	}
	if n := strings.Count(string(data), "config/.env"); n != 1 {
		t.Errorf("pattern should appear exactly once, found %d:\n%s", n, data)
	}
}

func TestBuildPrompt_SubstitutesAndFormats(t *testing.T) {
	e := &model.Execution{
		TicketID:      "PROJ-42",
		RepoURL:       "https://github.com/owner/repo.git",
		OriginBranch:  "main",
		FeatureBranch: "feat/x",
		Prompt: model.Prompt{
			Whats:       []string{"do a thing", "  ", "do another"},
			Hows:        []string{"carefully"},
			Acceptances: nil,
		},
	}
	out := buildPrompt(e, "/tmp/checkout", forge.GitHub{}.PRWorkflow())

	mustContain := []string{
		"PROJ-42",
		"https://github.com/owner/repo.git",
		"/tmp/checkout",
		"feat/x",
		"- do a thing",
		"- do another",
		"- carefully",
	}
	for _, s := range mustContain {
		if !strings.Contains(out, s) {
			t.Errorf("rendered prompt missing %q", s)
		}
	}

	// Blank bullet entries must be dropped, not rendered as empty bullets.
	if strings.Contains(out, "- \n") || strings.Contains(out, "-  ") {
		t.Errorf("rendered prompt contains an empty bullet:\n%s", out)
	}

	// Empty section renders the placeholder so downstream Markdown stays valid.
	if !strings.Contains(out, "_(none provided)_") {
		t.Errorf("empty acceptances should render the none-provided placeholder")
	}

	// The forge's PR workflow must be injected at {{FORGE_PR_WORKFLOW}} (GitHub's
	// fragment references the GitHub REST API), and the placeholder resolved.
	if !strings.Contains(out, "api.github.com") {
		t.Error("forge PR workflow not injected into the rendered prompt")
	}

	// Every known placeholder token must be substituted. (The template prose
	// itself mentions a literal "{{ … }}" when describing placeholders, so we
	// check for the specific tokens rather than the bare "{{" delimiter.)
	placeholders := []string{
		"{{TICKET_ID}}", "{{REPO_URL}}", "{{WORKSPACE_DIR}}",
		"{{FEATURE_BRANCH}}", "{{ORIGIN_BRANCH}}", "{{INSTRUCTION}}",
		"{{WHATS}}", "{{HOWS}}", "{{ACCEPTANCES}}", "{{FORGE_PR_WORKFLOW}}",
	}
	for _, p := range placeholders {
		if strings.Contains(out, p) {
			t.Errorf("rendered prompt still contains unresolved placeholder %q", p)
		}
	}
}

// TestBuildPrompt_InstructionAndNoTicket covers the decoupled input: a free-form
// instruction renders into the prompt, and an empty ticket renders as "_(none)_"
// (the marker the template keys on to skip Jira phases).
func TestBuildPrompt_InstructionAndNoTicket(t *testing.T) {
	e := &model.Execution{
		RepoURL:       "https://github.com/owner/repo.git",
		OriginBranch:  "main",
		FeatureBranch: "feat/x",
		Instruction:   "add a /healthz endpoint",
	}
	out := buildPrompt(e, "/tmp/checkout", forge.GitHub{}.PRWorkflow())

	if !strings.Contains(out, "add a /healthz endpoint") {
		t.Error("rendered prompt missing the instruction text")
	}
	// No ticket → the TICKET_ID line renders the none marker.
	if !strings.Contains(out, "_(none)_") {
		t.Error("empty ticket should render as _(none)_ so the template skips Jira phases")
	}
	if strings.Contains(out, "{{INSTRUCTION}}") {
		t.Error("instruction placeholder not substituted")
	}
}
