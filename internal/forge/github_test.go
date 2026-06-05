package forge

import (
	"strings"
	"testing"
)

func TestFor_SelectsProvider(t *testing.T) {
	if f := For("https://github.com/owner/repo.git"); f == nil || f.Name() != "github" {
		t.Errorf("For(github url) = %v, want github forge", f)
	}
	if f := For("https://gitlab.com/owner/repo.git"); f == nil || f.Name() != "gitlab" {
		t.Errorf("For(gitlab url) = %v, want gitlab forge", f)
	}
	if f := For("https://bitbucket.org/owner/repo.git"); f != nil {
		t.Errorf("For(unknown host) = %v, want nil", f)
	}
}

func TestGitHub_CloneURLNormalizesKnownForms(t *testing.T) {
	const want = "https://github.com/owner/repo.git"
	forms := []string{
		"https://github.com/owner/repo.git",
		"git@github.com:owner/repo.git",
		"ssh://git@github.com/owner/repo.git",
	}
	gh := GitHub{}
	for _, form := range forms {
		if !gh.Matches(form) {
			t.Errorf("Matches(%q) = false, want true", form)
		}
		if got := gh.CloneURL(form); got != want {
			t.Errorf("CloneURL(%q) = %q, want %q", form, got, want)
		}
	}
}

func TestGitHub_CloneURLNeverEmbedsCredentials(t *testing.T) {
	// The whole point of dropping token-in-URL: the clone URL must never carry
	// credentials, regardless of GITHUB_TOKEN.
	t.Setenv("GITHUB_TOKEN", "tok123")
	got := GitHub{}.CloneURL("git@github.com:owner/repo.git")
	if strings.Contains(got, "tok123") || strings.Contains(got, "x-access-token") || strings.Contains(got, "@") {
		t.Errorf("clone URL must not embed credentials, got %q", got)
	}
}

func TestGitHub_DetectPRURL(t *testing.T) {
	gh := GitHub{}
	line := "created PR at https://github.com/owner/repo/pull/42 nice"
	if got := gh.DetectPRURL(line); got != "https://github.com/owner/repo/pull/42" {
		t.Errorf("DetectPRURL = %q", got)
	}
	if got := gh.DetectPRURL("no url here"); got != "" {
		t.Errorf("DetectPRURL(no url) = %q, want empty", got)
	}
}

func TestGitHub_CredentialHelperReferencesTokenByName(t *testing.T) {
	// The helper must reference the env var, not bake in any literal secret.
	if !strings.Contains(GitHub{}.CredentialHelper(), "${GITHUB_TOKEN}") {
		t.Error("credential helper should read $GITHUB_TOKEN from the environment")
	}
}

func TestGitHub_PRWorkflowIsGitHubSpecific(t *testing.T) {
	wf := GitHub{}.PRWorkflow()
	if wf == "" {
		t.Fatal("PRWorkflow is empty")
	}
	// The embedded fragment is the GitHub PR instructions.
	for _, want := range []string{"api.github.com", "gh pr create", "{{FEATURE_BRANCH}}"} {
		if !strings.Contains(wf, want) {
			t.Errorf("PRWorkflow missing %q", want)
		}
	}
}
