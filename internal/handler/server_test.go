package handler

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/arisatriop/claude-runner/internal/broker"
	"github.com/arisatriop/claude-runner/internal/config"
	"github.com/arisatriop/claude-runner/internal/core"
	"github.com/arisatriop/claude-runner/internal/executor"
	"github.com/arisatriop/claude-runner/internal/model"
	"github.com/arisatriop/claude-runner/internal/store"
)

func newService(t *testing.T) *core.Service {
	t.Helper()
	repo, err := store.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { repo.Close() })
	return core.New(repo, broker.New())
}

func newServer(t *testing.T) *Server {
	t.Helper()
	svc := newService(t)
	return NewServer(context.Background(), svc, executor.New(&config.Config{}, svc), nil, nil, nil, nil, nil, "", 1)
}

// TestServer_BailsWhenShuttingDown verifies C2: if shutdown has fired (runCtx
// cancelled) and the concurrency slots are occupied, a newly dispatched run does
// not start the executor — it bails and is marked failed, so the shutdown drain
// can't be blocked by a never-starting run.
func TestServer_BailsWhenShuttingDown(t *testing.T) {
	svc := newService(t)
	ctx, cancel := context.WithCancel(context.Background())
	s := NewServer(ctx, svc, executor.New(&config.Config{}, svc), nil, nil, nil, nil, nil, "", 1)

	s.sem <- struct{}{} // occupy the only slot so the run can't acquire one
	cancel()            // simulate shutdown

	body := `{"ticketId":"T","repoUrl":"https://github.com/o/r.git","originBranch":"main","featureBranch":"feat/x","instruction":"do x"}`
	req := httptest.NewRequest(http.MethodPost, "/api/v1/executions", strings.NewReader(body))
	rec := httptest.NewRecorder()
	s.handleExecute(rec, req)

	if rec.Code != http.StatusCreated {
		t.Fatalf("status = %d, want %d", rec.Code, http.StatusCreated)
	}
	if loc := rec.Header().Get("Location"); loc == "" {
		t.Error("expected a Location header on 201")
	}
	if !s.WaitForRuns(2 * time.Second) {
		t.Fatal("run goroutine did not drain — it likely blocked instead of bailing")
	}

	var resp model.Execution
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	got, ok, err := svc.Get(context.Background(), resp.ID)
	if err != nil || !ok {
		t.Fatalf("Get(%s) ok=%v err=%v", resp.ID, ok, err)
	}
	if got.Status != model.StatusFailed {
		t.Errorf("status = %q, want %q (should bail to failed on shutdown)", got.Status, model.StatusFailed)
	}
}

func TestServer_RejectsInvalidJSON(t *testing.T) {
	s := newServer(t)
	req := httptest.NewRequest(http.MethodPost, "/api/v1/executions", strings.NewReader("{not json"))
	rec := httptest.NewRecorder()

	s.handleExecute(rec, req)

	if rec.Code != http.StatusBadRequest {
		t.Errorf("status = %d, want %d", rec.Code, http.StatusBadRequest)
	}
}

func TestServer_RejectsMissingRequiredFields(t *testing.T) {
	cases := map[string]string{
		"missing all":           `{}`,
		"missing repoUrl":       `{"ticketId":"T-1","originBranch":"main","featureBranch":"feat/x"}`,
		"missing originBranch":  `{"ticketId":"T-1","repoUrl":"https://github.com/o/r","featureBranch":"feat/x"}`,
		"missing featureBranch": `{"ticketId":"T-1","repoUrl":"https://github.com/o/r","originBranch":"main"}`,
	}
	for name, body := range cases {
		t.Run(name, func(t *testing.T) {
			s := newServer(t)
			req := httptest.NewRequest(http.MethodPost, "/api/v1/executions", strings.NewReader(body))
			rec := httptest.NewRecorder()

			s.handleExecute(rec, req)

			if rec.Code != http.StatusBadRequest {
				t.Errorf("status = %d, want %d (body: %s)", rec.Code, http.StatusBadRequest, body)
			}
		})
	}
}

// TestServer_AcceptsInstructionWithoutTicket verifies the decoupled input: a
// free-form instruction with no ticketId is accepted (ticketId is now optional).
func TestServer_AcceptsInstructionWithoutTicket(t *testing.T) {
	// Use a cancelled runCtx with the only slot occupied so the dispatched run
	// bails instead of shelling out to a real git clone.
	svc := newService(t)
	ctx, cancel := context.WithCancel(context.Background())
	s := NewServer(ctx, svc, executor.New(&config.Config{}, svc), nil, nil, nil, nil, nil, "", 1)
	s.sem <- struct{}{}
	cancel()

	body := `{"repoUrl":"https://github.com/o/r.git","originBranch":"main","featureBranch":"feat/x","instruction":"add a healthcheck endpoint"}`
	req := httptest.NewRequest(http.MethodPost, "/api/v1/executions", strings.NewReader(body))
	rec := httptest.NewRecorder()
	s.handleExecute(rec, req)

	if rec.Code != http.StatusCreated {
		t.Fatalf("status = %d, want %d (instruction without ticket should be accepted)", rec.Code, http.StatusCreated)
	}
	var resp model.Execution
	json.Unmarshal(rec.Body.Bytes(), &resp)
	if resp.Instruction != "add a healthcheck endpoint" {
		t.Errorf("instruction not round-tripped: %q", resp.Instruction)
	}
	if resp.TicketID != "" {
		t.Errorf("ticketId = %q, want empty", resp.TicketID)
	}
	_ = s.WaitForRuns(2 * time.Second)
}

// TestServer_RejectsNoInstructionOrPrompt verifies a request with valid repo and
// branches but neither instruction nor prompt (and no ticket provider) is
// rejected.
func TestServer_RejectsNoInstructionOrPrompt(t *testing.T) {
	s := newServer(t)
	body := `{"repoUrl":"https://github.com/o/r.git","originBranch":"main","featureBranch":"feat/x"}`
	req := httptest.NewRequest(http.MethodPost, "/api/v1/executions", strings.NewReader(body))
	rec := httptest.NewRecorder()
	s.handleExecute(rec, req)

	if rec.Code != http.StatusBadRequest {
		t.Errorf("status = %d, want %d (no instruction or prompt)", rec.Code, http.StatusBadRequest)
	}
}

// fakeTickets is a TicketProvider stub for the input-provider path.
type fakeTickets struct {
	instr string
	err   error
}

func (f fakeTickets) Instruction(_ context.Context, ticketID string) (string, error) {
	return f.instr, f.err
}

// TestServer_PopulatesInstructionFromTicket verifies the input-provider seam: a
// request with only a ticketId (no instruction/prompt) has its instruction
// filled from the configured ticket provider, and is then accepted.
func TestServer_PopulatesInstructionFromTicket(t *testing.T) {
	svc := newService(t)
	ctx, cancel := context.WithCancel(context.Background())
	s := NewServer(ctx, svc, executor.New(&config.Config{}, svc), fakeTickets{instr: "PROJ-1: do the thing"}, nil, nil, nil, nil, "", 1)
	s.sem <- struct{}{} // occupy the slot
	cancel()            // so the dispatched run bails instead of cloning

	body := `{"ticketId":"PROJ-1","repoUrl":"https://github.com/o/r.git","originBranch":"main","featureBranch":"feat/x"}`
	req := httptest.NewRequest(http.MethodPost, "/api/v1/executions", strings.NewReader(body))
	rec := httptest.NewRecorder()
	s.handleExecute(rec, req)

	if rec.Code != http.StatusCreated {
		t.Fatalf("status = %d, want %d (ticket should resolve to an instruction)", rec.Code, http.StatusCreated)
	}
	var resp model.Execution
	json.Unmarshal(rec.Body.Bytes(), &resp)
	if resp.Instruction != "PROJ-1: do the thing" {
		t.Errorf("instruction = %q, want it populated from the ticket", resp.Instruction)
	}
	_ = s.WaitForRuns(2 * time.Second)
}

// TestServer_TicketResolutionFailureIs502 verifies a ticket-fetch error surfaces
// as 502 rather than a confusing 400.
func TestServer_TicketResolutionFailureIs502(t *testing.T) {
	svc := newService(t)
	s := NewServer(context.Background(), svc, executor.New(&config.Config{}, svc),
		fakeTickets{err: errTicket}, nil, nil, nil, nil, "", 1)

	body := `{"ticketId":"PROJ-9","repoUrl":"https://github.com/o/r.git","originBranch":"main","featureBranch":"feat/x"}`
	req := httptest.NewRequest(http.MethodPost, "/api/v1/executions", strings.NewReader(body))
	rec := httptest.NewRecorder()
	s.handleExecute(rec, req)

	if rec.Code != http.StatusBadGateway {
		t.Errorf("status = %d, want %d (ticket fetch failed)", rec.Code, http.StatusBadGateway)
	}
}

var errTicket = fmt.Errorf("jira unreachable")

// TestServer_Cancel covers the cancel endpoint: 404 for an unknown id, 409 for a
// known-but-not-running execution, and 202 + an invoked cancel for a running one.
func TestServer_Cancel(t *testing.T) {
	ctx := context.Background()
	svc := newService(t)
	s := NewServer(ctx, svc, executor.New(&config.Config{}, svc), nil, nil, nil, nil, nil, "", 1)

	// Unknown id → 404.
	rec := httptest.NewRecorder()
	s.handleCancel(rec, cancelReq("missing"))
	if rec.Code != http.StatusNotFound {
		t.Errorf("unknown id status = %d, want 404", rec.Code)
	}

	// Known but not running → 409.
	svc.Save(ctx, &model.Execution{ID: "e1", Status: model.StatusDone, CreatedAt: time.Now(), UpdatedAt: time.Now()})
	rec = httptest.NewRecorder()
	s.handleCancel(rec, cancelReq("e1"))
	if rec.Code != http.StatusConflict {
		t.Errorf("not-running status = %d, want 409", rec.Code)
	}

	// Running (cancel registered) → 202 and the cancel func is invoked.
	svc.Save(ctx, &model.Execution{ID: "e2", Status: model.StatusRunning, CreatedAt: time.Now(), UpdatedAt: time.Now()})
	cancelled := make(chan struct{})
	s.register("e2", func() { close(cancelled) })
	rec = httptest.NewRecorder()
	s.handleCancel(rec, cancelReq("e2"))
	if rec.Code != http.StatusAccepted {
		t.Errorf("running status = %d, want 202", rec.Code)
	}
	select {
	case <-cancelled:
	default:
		t.Error("cancel function was not invoked")
	}
}

// cancelReq builds a request with the {id} path value set, as the router would.
func cancelReq(id string) *http.Request {
	req := httptest.NewRequest(http.MethodPost, "/api/v1/executions/"+id+"/cancel", nil)
	req.SetPathValue("id", id)
	return req
}

// TestServer_RoutesAuthAndRequestID exercises the full middleware chain: an
// authenticated request reaches the route and gets a request id; an
// unauthenticated one is rejected.
func TestServer_RoutesAuthAndRequestID(t *testing.T) {
	s := newServer(t)
	h := s.Routes("secret")

	// Missing token → 401.
	req := httptest.NewRequest(http.MethodGet, "/api/v1/executions?ticketId=T", nil)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Errorf("no-token status = %d, want 401", rec.Code)
	}

	// With token → 200 and an X-Request-Id header.
	req = httptest.NewRequest(http.MethodGet, "/api/v1/executions?ticketId=T", nil)
	req.Header.Set("Authorization", "Bearer secret")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Errorf("authed status = %d, want 200", rec.Code)
	}
	if rec.Header().Get("X-Request-Id") == "" {
		t.Error("expected X-Request-Id header from middleware")
	}
}
