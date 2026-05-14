package handler

import (
	"encoding/json"
	"net/http"

	"github.com/arisatriop/claude-runner/internal/store"
)

type ListHandler struct {
	store *store.Store
}

func NewListHandler(s *store.Store) *ListHandler {
	return &ListHandler{store: s}
}

func (h *ListHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	ticketID := r.URL.Query().Get("ticketId")
	if ticketID == "" {
		http.Error(w, "ticketId query param required", http.StatusBadRequest)
		return
	}

	executions := h.store.GetByTicketID(ticketID)
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(executions)
}
