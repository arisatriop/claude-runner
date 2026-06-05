package handler

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"sync"
	"time"

	"github.com/arisatriop/claude-runner/internal/executor"
	"github.com/arisatriop/claude-runner/internal/model"
	"github.com/google/uuid"
)

// Server is the single HTTP API surface. It holds the shared dependencies and
// the run-dispatch state (concurrency semaphore + in-flight wait group), exposes
// the routes via Routes(), and the run methods as handlers.
type Server struct {
	svc      Service
	executor *executor.Executor
	sem      chan struct{}

	runCtx context.Context // cancelled on shutdown to stop in-flight runs
	wg     sync.WaitGroup  // tracks in-flight run goroutines for graceful drain
}

func NewServer(runCtx context.Context, s Service, ex *executor.Executor, maxConcurrent int) *Server {
	return &Server{
		svc:      s,
		executor: ex,
		sem:      make(chan struct{}, maxConcurrent),
		runCtx:   runCtx,
	}
}

// Routes builds the versioned API mux wrapped in the middleware chain. The chain
// runs outermost-first: recover panics, tag a request id, log the request, then
// enforce the bearer token before the route handler runs.
func (s *Server) Routes(apiToken string) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /api/v1/executions", s.handleExecute)
	mux.HandleFunc("GET /api/v1/executions", s.handleList)
	mux.HandleFunc("GET /api/v1/executions/{id}", s.handleGet)
	mux.HandleFunc("GET /api/v1/executions/{id}/logs", s.handleStream)

	var h http.Handler = mux
	h = RequireBearerToken(apiToken, h)
	h = withCORS(h)
	h = withLogging(h)
	h = withRequestID(h)
	h = withRecovery(h)
	return h
}

// WaitForRuns blocks until all in-flight runs finish or timeout elapses,
// returning true if they all finished. Used by graceful shutdown to drain.
func (s *Server) WaitForRuns(timeout time.Duration) bool {
	done := make(chan struct{})
	go func() { s.wg.Wait(); close(done) }()
	select {
	case <-done:
		return true
	case <-time.After(timeout):
		return false
	}
}

func (s *Server) handleExecute(w http.ResponseWriter, r *http.Request) {
	var req model.Execution
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "invalid request body", http.StatusBadRequest)
		return
	}
	if req.RepoURL == "" || req.OriginBranch == "" || req.FeatureBranch == "" {
		http.Error(w, "repoUrl, originBranch, and featureBranch are required", http.StatusBadRequest)
		return
	}
	if err := validateInputs(&req); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if err := validateRepoURL(req.RepoURL); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if err := validateFeatureBranch(req.FeatureBranch); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}

	exec := req
	exec.ID = uuid.New().String()
	exec.Status = model.StatusPending
	exec.CreatedAt = time.Now()
	exec.UpdatedAt = time.Now()
	if err := s.svc.Save(r.Context(), &exec); err != nil {
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}

	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		s.svc.UpdateStatus(exec.ID, model.StatusQueued)
		// Acquire a concurrency slot, but bail out if shutdown fires while we
		// wait so a queued run doesn't block the drain forever.
		select {
		case s.sem <- struct{}{}:
		case <-s.runCtx.Done():
			s.svc.UpdateStatus(exec.ID, model.StatusFailed)
			return
		}
		defer func() { <-s.sem }()
		s.executor.Run(s.runCtx, &exec)
	}()

	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusAccepted)
	json.NewEncoder(w).Encode(exec)
}

func (s *Server) handleGet(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if id == "" {
		http.Error(w, "missing execution id", http.StatusBadRequest)
		return
	}
	exec, ok, err := s.svc.Get(r.Context(), id)
	if err != nil {
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}
	if !ok {
		http.Error(w, "execution not found", http.StatusNotFound)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(exec)
}

func (s *Server) handleList(w http.ResponseWriter, r *http.Request) {
	ticketID := r.URL.Query().Get("ticketId")
	if ticketID == "" {
		http.Error(w, "ticketId query param required", http.StatusBadRequest)
		return
	}
	executions, err := s.svc.GetByTicketID(r.Context(), ticketID)
	if err != nil {
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(executions)
}

func (s *Server) handleStream(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if id == "" {
		http.Error(w, "missing execution id", http.StatusBadRequest)
		return
	}
	_, ok, err := s.svc.Get(r.Context(), id)
	if err != nil {
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}
	if !ok {
		http.Error(w, "execution not found", http.StatusNotFound)
		return
	}

	flusher, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "streaming not supported", http.StatusInternalServerError)
		return
	}

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")

	ch, err := s.svc.Subscribe(r.Context(), id)
	if err != nil {
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}
	defer s.svc.Unsubscribe(id, ch)

	ctx := r.Context()
	for {
		select {
		case <-ctx.Done():
			return
		case event, ok := <-ch:
			if !ok {
				return
			}
			fmt.Fprintf(w, "event: %s\ndata: %s\n\n", event.Type, event.Payload)
			flusher.Flush()

			if event.Type == "status" && (event.Payload == model.StatusDone || event.Payload == model.StatusFailed) {
				return
			}
		}
	}
}
