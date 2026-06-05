package handler

import (
	"context"
	"encoding/json"
	"net/http"
	"sync"
	"time"

	"github.com/arisatriop/claude-runner/internal/executor"
	"github.com/arisatriop/claude-runner/internal/model"
	"github.com/google/uuid"
)

type ExecuteHandler struct {
	svc      Service
	executor *executor.Executor
	sem      chan struct{}

	runCtx context.Context // cancelled on shutdown to stop in-flight runs
	wg     sync.WaitGroup  // tracks in-flight run goroutines for graceful drain
}

func NewExecuteHandler(runCtx context.Context, s Service, ex *executor.Executor, maxConcurrent int) *ExecuteHandler {
	return &ExecuteHandler{
		svc:      s,
		executor: ex,
		sem:      make(chan struct{}, maxConcurrent),
		runCtx:   runCtx,
	}
}

// WaitForRuns blocks until all in-flight runs finish or timeout elapses,
// returning true if they all finished. Used by graceful shutdown to drain.
func (h *ExecuteHandler) WaitForRuns(timeout time.Duration) bool {
	done := make(chan struct{})
	go func() { h.wg.Wait(); close(done) }()
	select {
	case <-done:
		return true
	case <-time.After(timeout):
		return false
	}
}

func (h *ExecuteHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	var req model.Execution
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "invalid request body", http.StatusBadRequest)
		return
	}
	if req.TicketID == "" || req.RepoURL == "" || req.OriginBranch == "" || req.FeatureBranch == "" {
		http.Error(w, "ticketId, repoUrl, originBranch, and featureBranch are required", http.StatusBadRequest)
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
	if err := h.svc.Save(r.Context(), &exec); err != nil {
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}

	h.wg.Add(1)
	go func() {
		defer h.wg.Done()
		h.svc.UpdateStatus(exec.ID, model.StatusQueued)
		// Acquire a concurrency slot, but bail out if shutdown fires while we
		// wait so a queued run doesn't block the drain forever.
		select {
		case h.sem <- struct{}{}:
		case <-h.runCtx.Done():
			h.svc.UpdateStatus(exec.ID, model.StatusFailed)
			return
		}
		defer func() { <-h.sem }()
		h.executor.Run(h.runCtx, &exec)
	}()

	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusAccepted)
	json.NewEncoder(w).Encode(exec)
}
