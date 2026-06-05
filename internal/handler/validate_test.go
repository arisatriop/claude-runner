package handler

import (
	"testing"

	"github.com/arisatriop/claude-runner/internal/model"
)

func TestValidateInputs(t *testing.T) {
	// At least one of instruction or structured prompt is required.
	ok := []*model.Execution{
		{Instruction: "do the thing"},
		{Prompt: model.Prompt{Whats: []string{"a what"}}},
		{Instruction: "x", Prompt: model.Prompt{Hows: []string{"a how"}}},
	}
	for _, e := range ok {
		if err := validateInputs(e); err != nil {
			t.Errorf("validateInputs(%+v) = %v, want nil", e, err)
		}
	}

	bad := []*model.Execution{
		{},                   // nothing
		{Instruction: "   "}, // blank instruction
		{Prompt: model.Prompt{Whats: []string{""}}}, // blank prompt entries only
	}
	for _, e := range bad {
		if err := validateInputs(e); err == nil {
			t.Errorf("validateInputs(%+v) = nil, want error", e)
		}
	}
}

func TestValidateRepoURL(t *testing.T) {
	valid := []string{
		"https://github.com/owner/repo.git",
		"git@github.com:owner/repo.git",
		"ssh://git@github.com/owner/repo.git",
		"https://gitlab.com/owner/repo.git",
	}
	for _, u := range valid {
		if err := validateRepoURL(u); err != nil {
			t.Errorf("validateRepoURL(%q) = %v, want nil", u, err)
		}
	}

	invalid := []string{
		"",
		"   ",
		"-oProxyCommand=evil",        // option injection
		"file:///etc/passwd",         // local path
		"/local/path/repo",           // not a remote
		"ftp://example.com/repo.git", // unsupported scheme
	}
	for _, u := range invalid {
		if err := validateRepoURL(u); err == nil {
			t.Errorf("validateRepoURL(%q) = nil, want error", u)
		}
	}
}

func TestValidateFeatureBranch(t *testing.T) {
	valid := []string{"feat/x", "fix-123", "release/v2"}
	for _, b := range valid {
		if err := validateFeatureBranch(b); err != nil {
			t.Errorf("validateFeatureBranch(%q) = %v, want nil", b, err)
		}
	}

	invalid := []string{"", "  ", "main", "master", "MAIN", "Master", "--force"}
	for _, b := range invalid {
		if err := validateFeatureBranch(b); err == nil {
			t.Errorf("validateFeatureBranch(%q) = nil, want error", b)
		}
	}
}
