// Package ui embeds the board UI and exposes a net/http handler that serves it.
// No auth — the API routes enforce the bearer token; the HTML itself is public
// so the token input form is always reachable.
//
// Three pages are served (the API lives under /api/ on the parent mux):
//
//	/                      → index.html      the execution board (home)
//	/tickets               → tickets.html    Jira ticket list + filters (run a ticket)
//	/executions/...        → executions.html log-history page for a run or ticket
//
// All three are single self-contained documents (no external build step).
package ui

import (
	_ "embed"
	"net/http"
)

//go:embed index.html
var indexHTML []byte

//go:embed tickets.html
var ticketsHTML []byte

//go:embed executions.html
var executionsHTML []byte

//go:embed ticket.html
var ticketHTML []byte

// Handler returns an http.Handler that routes the UI pages. Any path not matched
// by the more specific patterns falls through to the board (index.html), so deep
// links and client-side navigation both resolve.
//
//	/tickets       → ticket list + filters
//	/ticket/{key}  → a single ticket's detail (description, comments, history)
//	/executions/…  → execution log history
//	/              → board
func Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/tickets", page(ticketsHTML))
	mux.HandleFunc("/ticket/", page(ticketHTML))
	mux.HandleFunc("/executions/", page(executionsHTML))
	mux.HandleFunc("/", page(indexHTML))
	return mux
}

// page serves a static HTML document.
func page(body []byte) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write(body)
	}
}
