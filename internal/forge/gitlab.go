package forge

import (
	_ "embed"
	"regexp"
	"strings"
)

// GitLab is the gitlab.com Forge implementation. It demonstrates that adding a
// provider is one self-contained file: clone-URL normalization, git auth, MR-URL
// detection, and the provider-specific MR workflow — no template or caller
// changes. (Self-hosted GitLab hosts aren't matched by URL yet; gitlab.com only,
// mirroring the github.com-only GitHub forge.)
type GitLab struct{}

func (GitLab) Name() string { return "gitlab" }

func (GitLab) Matches(repoURL string) bool {
	_, ok := gitlabHTTPSURL(repoURL)
	return ok
}

func (GitLab) CloneURL(repoURL string) string {
	u, _ := gitlabHTTPSURL(repoURL)
	return u
}

// gitLabCredentialHelper feeds the GitLab token to git from the environment.
// GitLab accepts any username with a token as the password over HTTPS; "oauth2"
// is the conventional choice. The secret stays only in the process env.
const gitLabCredentialHelper = `!f() { echo "username=oauth2"; echo "password=${GITLAB_TOKEN}"; }; f`

func (GitLab) CredentialHelper() string { return gitLabCredentialHelper }

var mrURLRe = regexp.MustCompile(`https://gitlab\.com/[^\s]+/-/merge_requests/\d+`)

func (GitLab) DetectPRURL(line string) string { return mrURLRe.FindString(line) }

//go:embed templates/gitlab-mr.md
var gitLabMRWorkflow string

func (GitLab) PRWorkflow() string { return gitLabMRWorkflow }

// gitlabHTTPSURL normalizes any supported gitlab.com URL shape to a clean,
// credential-free HTTPS URL and reports whether it was a gitlab.com URL. GitLab
// paths may contain subgroups (group/subgroup/repo), which is preserved.
// Recognized shapes:
//
//   - HTTPS:   https://gitlab.com/group/.../repo[.git]
//   - SCP-SSH: git@gitlab.com:group/.../repo[.git]
//   - SSH:     ssh://git@gitlab.com/group/.../repo[.git]
func gitlabHTTPSURL(repoURL string) (string, bool) {
	var path string
	switch {
	case strings.HasPrefix(repoURL, "https://gitlab.com/"):
		path = strings.TrimPrefix(repoURL, "https://gitlab.com/")
	case strings.HasPrefix(repoURL, "git@gitlab.com:"):
		path = strings.TrimPrefix(repoURL, "git@gitlab.com:")
	case strings.HasPrefix(repoURL, "ssh://git@gitlab.com/"):
		path = strings.TrimPrefix(repoURL, "ssh://git@gitlab.com/")
	default:
		return repoURL, false
	}
	return "https://gitlab.com/" + path, true
}
