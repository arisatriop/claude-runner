package handler

import (
	"fmt"
	"net/http"
	"strings"

	"github.com/arisatriop/claude-runner/internal/store"
)

type StreamHandler struct {
	store *store.Store
}

func NewStreamHandler(s *store.Store) *StreamHandler {
	return &StreamHandler{store: s}
}

// ServeHTTP expects the execution ID as the last path segment.
// Route: GET /api/executions/{id}/logs
func (h *StreamHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	id := extractID(r.URL.Path)
	if id == "" {
		http.Error(w, "missing execution id", http.StatusBadRequest)
		return
	}
	if _, ok := h.store.Get(id); !ok {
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
	w.Header().Set("Access-Control-Allow-Origin", "*")

	ch := h.store.Subscribe(id)
	defer h.store.Unsubscribe(id, ch)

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

			if event.Type == "status" && (event.Payload == "done" || event.Payload == "failed") {
				return
			}
		}
	}
}

func extractID(path string) string {
	// /api/executions/{id}/logs
	parts := strings.Split(strings.Trim(path, "/"), "/")
	// ["api", "executions", "{id}", "logs"]
	if len(parts) == 4 && parts[0] == "api" && parts[1] == "executions" && parts[3] == "logs" {
		return parts[2]
	}
	return ""
}
