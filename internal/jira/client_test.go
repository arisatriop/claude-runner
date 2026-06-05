package jira

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/arisatriop/claude-runner/internal/config"
)

// TestGetIssue_UsesConfiguredRepoURLField verifies the repo-URL custom field id
// is taken from config (A8: configurable, not hardcoded) and read out correctly.
func TestGetIssue_UsesConfiguredRepoURLField(t *testing.T) {
	const field = "customfield_99999"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprintf(w, `{"key":"PROJ-1","fields":{"summary":"Do the thing","%s":"https://github.com/o/r.git"}}`, field)
	}))
	defer srv.Close()

	c := New(&config.Config{
		JiraBaseURL:      srv.URL,
		JiraEmail:        "me@example.com",
		JiraAPIToken:     "tok",
		JiraRepoURLField: field,
	})

	issue, err := c.GetIssue(context.Background(), "PROJ-1")
	if err != nil {
		t.Fatal(err)
	}
	if issue.Fields.Summary != "Do the thing" {
		t.Errorf("summary = %q", issue.Fields.Summary)
	}
	if issue.Fields.RepoURL != "https://github.com/o/r.git" {
		t.Errorf("repoURL = %q, want it read from the configured field %q", issue.Fields.RepoURL, field)
	}
}

// TestInstruction_ComposesSummaryAndDescription verifies the instruction the
// provider hands back combines the ticket key, summary, and description.
func TestInstruction_ComposesSummaryAndDescription(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"key":"PROJ-7","fields":{"summary":"Add healthz","description":"Return 200 OK on /healthz."}}`)
	}))
	defer srv.Close()

	c := New(&config.Config{JiraBaseURL: srv.URL})
	instr, err := c.Instruction(context.Background(), "PROJ-7")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"PROJ-7", "Add healthz", "Return 200 OK on /healthz."} {
		if !strings.Contains(instr, want) {
			t.Errorf("instruction missing %q:\n%s", want, instr)
		}
	}
}

func TestGetIssue_Non200IsError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotFound)
	}))
	defer srv.Close()

	c := New(&config.Config{JiraBaseURL: srv.URL})
	if _, err := c.GetIssue(context.Background(), "NOPE-1"); err == nil {
		t.Error("expected an error on non-200 response")
	}
}
