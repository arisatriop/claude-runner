package handler

import (
	"encoding/json"
	"net/http"
	"time"

	"github.com/arisatriop/claude-runner/internal/executor"
	"github.com/arisatriop/claude-runner/internal/model"
	"github.com/arisatriop/claude-runner/internal/store"
	"github.com/google/uuid"
)

type ExecuteHandler struct {
	store    *store.Store
	executor *executor.Executor
	sem      chan struct{}
}

func NewExecuteHandler(s *store.Store, ex *executor.Executor, maxConcurrent int) *ExecuteHandler {
	return &ExecuteHandler{
		store:    s,
		executor: ex,
		sem:      make(chan struct{}, maxConcurrent),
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
	h.store.Save(&exec)

	go func() {
		h.store.UpdateStatus(exec.ID, model.StatusQueued)
		h.sem <- struct{}{}
		defer func() { <-h.sem }()
		h.executor.Run(&exec)
	}()

	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusAccepted)
	json.NewEncoder(w).Encode(exec)
}
