package handler

import (
	"errors"
	"strings"

	"github.com/arisatriop/claude-runner/internal/model"
)

// validateInputs enforces that a request describes the work in at least one
// supported form: a free-form instruction or a structured prompt. A ticketId is
// optional metadata, so it is not required here.
func validateInputs(req *model.Execution) error {
	if strings.TrimSpace(req.Instruction) == "" && !req.Prompt.HasPrompt() {
		return errors.New("provide an instruction or a structured prompt (whats/hows/acceptances)")
	}
	return nil
}

// validateRepoURL guards against dangerous or malformed repo URLs before they
// reach `git clone`. It is not an allow-list of hosts — it blocks the dangerous
// shapes: option injection (a leading "-", which git would treat as a flag) and
// anything that isn't a recognizable remote git URL (e.g. local/file paths).
func validateRepoURL(raw string) error {
	s := strings.TrimSpace(raw)
	if s == "" {
		return errors.New("repoUrl is required")
	}
	if strings.HasPrefix(s, "-") {
		return errors.New("repoUrl must not start with '-'")
	}
	switch {
	case strings.HasPrefix(s, "https://"),
		strings.HasPrefix(s, "git@"),
		strings.HasPrefix(s, "ssh://"):
		return nil
	default:
		return errors.New("repoUrl must be an https://, ssh://, or git@ git remote")
	}
}

// validateFeatureBranch rejects branch names that are unsafe as a feature
// branch: empty, option-injection, or a protected base branch the runner must
// never force-push to.
func validateFeatureBranch(raw string) error {
	s := strings.TrimSpace(raw)
	if s == "" {
		return errors.New("featureBranch is required")
	}
	if strings.HasPrefix(s, "-") {
		return errors.New("featureBranch must not start with '-'")
	}
	switch strings.ToLower(s) {
	case "main", "master":
		return errors.New("featureBranch must not be a protected branch (main/master)")
	}
	return nil
}
