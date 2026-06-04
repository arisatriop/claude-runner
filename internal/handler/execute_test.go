package handler

import (
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/arisatriop/claude-runner/internal/executor"
	"github.com/arisatriop/claude-runner/internal/store"
)

func newExecuteHandler(t *testing.T) *ExecuteHandler {
	t.Helper()
	s := store.New(filepath.Join(t.TempDir(), "test.db"))
	return NewExecuteHandler(s, executor.New(s), 1)
}

func TestExecuteHandler_RejectsInvalidJSON(t *testing.T) {
	h := newExecuteHandler(t)
	req := httptest.NewRequest(http.MethodPost, "/api/executions", strings.NewReader("{not json"))
	rec := httptest.NewRecorder()

	h.ServeHTTP(rec, req)

	if rec.Code != http.StatusBadRequest {
		t.Errorf("status = %d, want %d", rec.Code, http.StatusBadRequest)
	}
}

func TestExecuteHandler_RejectsMissingRequiredFields(t *testing.T) {
	cases := map[string]string{
		"missing all":           `{}`,
		"missing repoUrl":       `{"ticketId":"T-1","originBranch":"main","featureBranch":"feat/x"}`,
		"missing originBranch":  `{"ticketId":"T-1","repoUrl":"https://github.com/o/r","featureBranch":"feat/x"}`,
		"missing featureBranch": `{"ticketId":"T-1","repoUrl":"https://github.com/o/r","originBranch":"main"}`,
	}
	for name, body := range cases {
		t.Run(name, func(t *testing.T) {
			h := newExecuteHandler(t)
			req := httptest.NewRequest(http.MethodPost, "/api/executions", strings.NewReader(body))
			rec := httptest.NewRecorder()

			h.ServeHTTP(rec, req)

			if rec.Code != http.StatusBadRequest {
				t.Errorf("status = %d, want %d (body: %s)", rec.Code, http.StatusBadRequest, body)
			}
		})
	}
}
