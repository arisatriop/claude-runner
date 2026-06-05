package forge

import (
	"strings"
	"testing"
)

func TestGitLab_CloneURLNormalizesKnownForms(t *testing.T) {
	const want = "https://gitlab.com/group/sub/repo.git"
	forms := []string{
		"https://gitlab.com/group/sub/repo.git",
		"git@gitlab.com:group/sub/repo.git",
		"ssh://git@gitlab.com/group/sub/repo.git",
	}
	gl := GitLab{}
	for _, form := range forms {
		if !gl.Matches(form) {
			t.Errorf("Matches(%q) = false, want true", form)
		}
		if got := gl.CloneURL(form); got != want {
			t.Errorf("CloneURL(%q) = %q, want %q (subgroups preserved)", form, got, want)
		}
	}
	if gl.Matches("https://github.com/o/r.git") {
		t.Error("GitLab must not match a github.com URL")
	}
}

func TestGitLab_CloneURLNeverEmbedsCredentials(t *testing.T) {
	t.Setenv("GITLAB_TOKEN", "tok123")
	got := GitLab{}.CloneURL("git@gitlab.com:group/repo.git")
	if strings.Contains(got, "tok123") || strings.Contains(got, "oauth2") || strings.Contains(got, "@") {
		t.Errorf("clone URL must not embed credentials, got %q", got)
	}
}

func TestGitLab_DetectMRURL(t *testing.T) {
	gl := GitLab{}
	line := "View it at https://gitlab.com/group/sub/repo/-/merge_requests/12 done"
	if got := gl.DetectPRURL(line); got != "https://gitlab.com/group/sub/repo/-/merge_requests/12" {
		t.Errorf("DetectPRURL = %q", got)
	}
	// A GitHub PR URL must not be picked up by the GitLab matcher.
	if got := gl.DetectPRURL("https://github.com/o/r/pull/3"); got != "" {
		t.Errorf("DetectPRURL(github pr) = %q, want empty", got)
	}
}

func TestGitLab_CredentialHelperReferencesTokenByName(t *testing.T) {
	if !strings.Contains(GitLab{}.CredentialHelper(), "${GITLAB_TOKEN}") {
		t.Error("credential helper should read $GITLAB_TOKEN from the environment")
	}
}

func TestGitLab_PRWorkflowIsGitLabSpecific(t *testing.T) {
	wf := GitLab{}.PRWorkflow()
	if wf == "" {
		t.Fatal("PRWorkflow is empty")
	}
	for _, want := range []string{"glab mr create", "gitlab.com/api/v4", "{{FEATURE_BRANCH}}"} {
		if !strings.Contains(wf, want) {
			t.Errorf("PRWorkflow missing %q", want)
		}
	}
}
