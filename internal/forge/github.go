package forge

import (
	_ "embed"
	"regexp"
	"strings"
)

// GitHub is the v1 Forge implementation.
type GitHub struct{}

//go:embed templates/github-pr.md
var githubPRWorkflow string

func (GitHub) PRWorkflow() string { return githubPRWorkflow }

func (GitHub) Name() string { return "github" }

func (GitHub) Matches(repoURL string) bool {
	_, ok := githubHTTPSURL(repoURL)
	return ok
}

func (GitHub) CloneURL(repoURL string) string {
	u, _ := githubHTTPSURL(repoURL)
	return u
}

// gitHubCredentialHelper feeds the GitHub token to git from the environment, so
// it never lands in the remote URL, the command args, or .git/config. git invokes
// this shell snippet and reads $GITHUB_TOKEN at call time; the secret therefore
// stays only in the process environment.
const gitHubCredentialHelper = `!f() { echo "username=x-access-token"; echo "password=${GITHUB_TOKEN}"; }; f`

func (GitHub) CredentialHelper() string { return gitHubCredentialHelper }

var prURLRe = regexp.MustCompile(`https://github\.com/[^\s]+/pull/\d+`)

func (GitHub) DetectPRURL(line string) string { return prURLRe.FindString(line) }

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
