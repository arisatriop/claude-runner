// Package forge is the seam over a git hosting provider (GitHub today, GitLab
// later). It captures everything provider-specific the runner needs: how to
// normalize a clone URL, how git should authenticate, and how to recognize an
// opened PR/MR URL in run output. Selection is by repo URL, so adding a provider
// is one new Forge implementation registered here — no caller changes.
//
// Note: opening the PR/MR itself is still performed by the claude run (see the
// runner-ship template); this interface intentionally does not yet drive PR
// creation from Go. That fuller step is deferred until it can be verified
// against a live repo.
package forge

// Forge abstracts a git hosting provider.
type Forge interface {
	// Name identifies the provider (e.g. "github").
	Name() string
	// Matches reports whether this forge handles the given repo URL.
	Matches(repoURL string) bool
	// CloneURL returns a clean, credential-free HTTPS clone URL for the repo.
	CloneURL(repoURL string) string
	// CredentialHelper returns a git credential.helper snippet that supplies the
	// provider token from the environment, so it never lands in the URL or config.
	CredentialHelper() string
	// DetectPRURL extracts an opened PR/MR URL from a line of run output, or "".
	DetectPRURL(line string) string
}

// registry holds the known forges, checked in order by For.
var registry = []Forge{GitHub{}}

// For returns the forge that handles repoURL, or nil if none does (e.g. a plain
// SSH remote git can clone generically without provider-specific auth).
func For(repoURL string) Forge {
	for _, f := range registry {
		if f.Matches(repoURL) {
			return f
		}
	}
	return nil
}
