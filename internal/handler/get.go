package handler

import (
	"encoding/json"
	"net/http"
)

type GetHandler struct {
	svc Service
}

func NewGetHandler(s Service) *GetHandler {
	return &GetHandler{svc: s}
}

func (h *GetHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if id == "" {
		http.Error(w, "missing execution id", http.StatusBadRequest)
		return
	}

	exec, ok, err := h.svc.Get(r.Context(), id)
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
