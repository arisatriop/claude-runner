package handler

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/arisatriop/claude-runner/internal/config"
	"github.com/arisatriop/claude-runner/internal/executor"
	"github.com/arisatriop/claude-runner/internal/model"
	"github.com/arisatriop/claude-runner/internal/store"
)

func newExecuteHandler(t *testing.T) *ExecuteHandler {
	t.Helper()
	s := store.New(filepath.Join(t.TempDir(), "test.db"))
	return NewExecuteHandler(context.Background(), s, executor.New(&config.Config{}, s), 1)
}

// TestExecuteHandler_BailsWhenShuttingDown verifies C2: if shutdown has fired
// (runCtx cancelled) and the concurrency slots are occupied, a newly dispatched
// run does not start the executor — it bails and is marked failed, so the
// shutdown drain can't be blocked by a never-starting run.
func TestExecuteHandler_BailsWhenShuttingDown(t *testing.T) {
	s := store.New(filepath.Join(t.TempDir(), "test.db"))
	ctx, cancel := context.WithCancel(context.Background())
	h := NewExecuteHandler(ctx, s, executor.New(&config.Config{}, s), 1)

	h.sem <- struct{}{} // occupy the only slot so the run can't acquire one
	cancel()            // simulate shutdown

	body := `{"ticketId":"T","repoUrl":"https://github.com/o/r.git","originBranch":"main","featureBranch":"feat/x"}`
	req := httptest.NewRequest(http.MethodPost, "/api/executions", strings.NewReader(body))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)

	if rec.Code != http.StatusAccepted {
		t.Fatalf("status = %d, want %d", rec.Code, http.StatusAccepted)
	}
	if !h.WaitForRuns(2 * time.Second) {
		t.Fatal("run goroutine did not drain — it likely blocked instead of bailing")
	}

	var resp model.Execution
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	got, _ := s.Get(resp.ID)
	if got.Status != model.StatusFailed {
		t.Errorf("status = %q, want %q (should bail to failed on shutdown)", got.Status, model.StatusFailed)
	}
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
