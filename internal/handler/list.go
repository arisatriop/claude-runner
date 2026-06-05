package handler

import (
	"encoding/json"
	"net/http"
)

type ListHandler struct {
	svc Service
}

func NewListHandler(s Service) *ListHandler {
	return &ListHandler{svc: s}
}

func (h *ListHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	ticketID := r.URL.Query().Get("ticketId")
	if ticketID == "" {
		http.Error(w, "ticketId query param required", http.StatusBadRequest)
		return
	}

	executions, err := h.svc.GetByTicketID(r.Context(), ticketID)
	if err != nil {
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(executions)
}
