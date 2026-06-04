package executor

import (
	"strings"
	"testing"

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

func TestWithGitHubAuth_NoToken(t *testing.T) {
	t.Setenv("GITHUB_TOKEN", "")
	url := "https://github.com/owner/repo.git"
	if got := withGitHubAuth(url); got != url {
		t.Errorf("with no token, URL must be unchanged: got %q, want %q", got, url)
	}
}

func TestWithGitHubAuth_RewritesKnownForms(t *testing.T) {
	t.Setenv("GITHUB_TOKEN", "tok123")
	const want = "https://x-access-token:tok123@github.com/owner/repo.git"
	forms := []string{
		"https://github.com/owner/repo.git",
		"git@github.com:owner/repo.git",
		"ssh://git@github.com/owner/repo.git",
	}
	for _, form := range forms {
		if got := withGitHubAuth(form); got != want {
			t.Errorf("withGitHubAuth(%q) = %q, want %q", form, got, want)
		}
	}
}

func TestWithGitHubAuth_NonGitHubUnchanged(t *testing.T) {
	t.Setenv("GITHUB_TOKEN", "tok123")
	url := "https://gitlab.com/owner/repo.git"
	if got := withGitHubAuth(url); got != url {
		t.Errorf("non-github URL must be unchanged: got %q, want %q", got, url)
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
	out := buildPrompt(e, "/tmp/checkout")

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

	// Every known placeholder token must be substituted. (The template prose
	// itself mentions a literal "{{ … }}" when describing placeholders, so we
	// check for the specific tokens rather than the bare "{{" delimiter.)
	placeholders := []string{
		"{{TICKET_ID}}", "{{REPO_URL}}", "{{WORKSPACE_DIR}}",
		"{{FEATURE_BRANCH}}", "{{ORIGIN_BRANCH}}",
		"{{WHATS}}", "{{HOWS}}", "{{ACCEPTANCES}}",
	}
	for _, p := range placeholders {
		if strings.Contains(out, p) {
			t.Errorf("rendered prompt still contains unresolved placeholder %q", p)
		}
	}
}
