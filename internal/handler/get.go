package handler

import (
	"encoding/json"
	"net/http"
	"strings"

	"github.com/arisatriop/claude-runner/internal/store"
)

type GetHandler struct {
	store *store.Store
}

func NewGetHandler(s *store.Store) *GetHandler {
	return &GetHandler{store: s}
}

func (h *GetHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimPrefix(r.PathValue("id"), "")
	if id == "" {
		http.Error(w, "missing execution id", http.StatusBadRequest)
		return
	}

	exec, ok := h.store.Get(id)
	if !ok {
		http.Error(w, "execution not found", http.StatusNotFound)
		return
	}

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(exec)
}
