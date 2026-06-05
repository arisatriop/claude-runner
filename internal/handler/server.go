package handler

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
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
	svc         Service
	executor    *executor.Executor
	tickets     TicketProvider  // optional; nil when no ticket source is configured
	lister      TicketLister    // optional; nil when no ticket source is configured
	searcher    TicketSearcher  // optional; nil when no ticket source is configured
	detailer    TicketDetailer  // optional; nil when no ticket source is configured
	meta        JiraMetadata    // optional; nil when no ticket source is configured
	readyStatus string          // Jira status label for ready tickets (case-insensitive)
	sem         chan struct{}

	runCtx context.Context // cancelled on shutdown to stop in-flight runs
	wg     sync.WaitGroup  // tracks in-flight run goroutines for graceful drain

	mu      sync.Mutex                    // guards cancels
	cancels map[string]context.CancelFunc // per-in-flight-run cancel, for the cancel endpoint
}

func NewServer(runCtx context.Context, s Service, ex *executor.Executor, tickets TicketProvider, lister TicketLister, searcher TicketSearcher, detailer TicketDetailer, meta JiraMetadata, readyStatus string, maxConcurrent int) *Server {
	return &Server{
		svc:         s,
		executor:    ex,
		tickets:     tickets,
		lister:      lister,
		searcher:    searcher,
		detailer:    detailer,
		meta:        meta,
		readyStatus: readyStatus,
		sem:         make(chan struct{}, maxConcurrent),
		runCtx:      runCtx,
		cancels:     make(map[string]context.CancelFunc),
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
	mux.HandleFunc("POST /api/v1/executions/{id}/cancel", s.handleCancel)
	mux.HandleFunc("GET /api/v1/tickets/ready", s.handleReadyTickets)
	mux.HandleFunc("GET /api/v1/tickets", s.handleSearchTickets)
	mux.HandleFunc("GET /api/v1/tickets/{key}", s.handleGetTicket)
	mux.HandleFunc("GET /api/v1/jira/projects", s.handleJiraProjects)
	mux.HandleFunc("GET /api/v1/jira/boards", s.handleJiraBoards)
	mux.HandleFunc("GET /api/v1/jira/statuses", s.handleJiraStatuses)
	mux.HandleFunc("GET /api/v1/jira/assignees", s.handleJiraAssignees)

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
	// When the only work description is a ticketId and a ticket source is
	// configured, populate the instruction from the ticket before validating.
	if strings.TrimSpace(req.Instruction) == "" && !req.Prompt.HasPrompt() && req.TicketID != "" && s.tickets != nil {
		instr, err := s.tickets.Instruction(r.Context(), req.TicketID)
		if err != nil {
			http.Error(w, "could not resolve ticket "+req.TicketID, http.StatusBadGateway)
			return
		}
		req.Instruction = instr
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

	// Per-run context derived from the shutdown context, so a run can be stopped
	// either by global shutdown or by the cancel endpoint.
	runCtx, cancel := context.WithCancel(s.runCtx)
	s.register(exec.ID, cancel)

	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		defer s.unregister(exec.ID) // also cancels, releasing the context
		s.svc.UpdateStatus(exec.ID, model.StatusQueued)
		// Acquire a concurrency slot, but bail out if shutdown/cancel fires while
		// we wait so a queued run doesn't block the drain forever.
		select {
		case s.sem <- struct{}{}:
		case <-runCtx.Done():
			s.svc.UpdateStatus(exec.ID, model.StatusFailed)
			return
		}
		defer func() { <-s.sem }()
		s.executor.Run(runCtx, &exec)
	}()

	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Location", "/api/v1/executions/"+exec.ID)
	w.WriteHeader(http.StatusCreated)
	_ = json.NewEncoder(w).Encode(exec)
}

// register records the cancel function for an in-flight run so the cancel
// endpoint can stop it.
func (s *Server) register(id string, cancel context.CancelFunc) {
	s.mu.Lock()
	s.cancels[id] = cancel
	s.mu.Unlock()
}

// unregister removes and invokes the run's cancel function (the latter releases
// the derived context whether or not the run was cancelled).
func (s *Server) unregister(id string) {
	s.mu.Lock()
	cancel := s.cancels[id]
	delete(s.cancels, id)
	s.mu.Unlock()
	if cancel != nil {
		cancel()
	}
}

// handleCancel stops an in-flight run. The run's context is cancelled, which
// kills the claude/git processes; the run then unwinds and is recorded as
// failed. Cancelling a finished or unknown-but-not-running execution is a 409.
func (s *Server) handleCancel(w http.ResponseWriter, r *http.Request) {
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

	s.mu.Lock()
	cancel, running := s.cancels[id]
	s.mu.Unlock()
	if !running {
		http.Error(w, "execution is not running", http.StatusConflict)
		return
	}
	cancel()
	w.WriteHeader(http.StatusAccepted)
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
	_ = json.NewEncoder(w).Encode(exec)
}

func (s *Server) handleReadyTickets(w http.ResponseWriter, r *http.Request) {
	type response struct {
		Label string              `json:"label"`
		Items []*model.ReadyTicket `json:"items"`
	}
	label := s.readyStatus
	if label == "" {
		label = "Awaiting for AI Agent"
	}
	resp := response{Label: label, Items: []*model.ReadyTicket{}}
	if s.lister != nil {
		tickets, err := s.lister.SearchReady(r.Context(), s.readyStatus)
		if err != nil {
			slog.Error("ready tickets fetch failed", "status", s.readyStatus, "err", err)
			http.Error(w, "failed to fetch ready tickets", http.StatusBadGateway)
			return
		}
		if tickets != nil {
			resp.Items = tickets
		}
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(resp)
}

func (s *Server) handleList(w http.ResponseWriter, r *http.Request) {
	ticketID := r.URL.Query().Get("ticketId")
	var (
		executions []*model.Execution
		err        error
	)
	if ticketID == "" {
		executions, err = s.svc.GetAll(r.Context(), 200)
	} else {
		executions, err = s.svc.GetByTicketID(r.Context(), ticketID)
	}
	if err != nil {
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}
	if executions == nil {
		executions = []*model.Execution{}
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(executions)
}

func (s *Server) handleSearchTickets(w http.ResponseWriter, r *http.Request) {
	if s.searcher == nil {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode([]*model.Ticket{})
		return
	}
	filters := map[string]string{
		"project":  r.URL.Query().Get("project"),
		"board":    r.URL.Query().Get("board"),
		"status":   r.URL.Query().Get("status"),
		"assignee": r.URL.Query().Get("assignee"),
		"text":     r.URL.Query().Get("text"),
		"sp_min":   r.URL.Query().Get("sp_min"),
	}
	tickets, err := s.searcher.SearchTickets(r.Context(), filters)
	if err != nil {
		slog.Error("search tickets failed", "err", err)
		http.Error(w, "failed to search tickets", http.StatusBadGateway)
		return
	}
	if tickets == nil {
		tickets = []*model.Ticket{}
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(tickets)
}

func (s *Server) handleJiraProjects(w http.ResponseWriter, r *http.Request) {
	if s.meta == nil {
		writeJSON(w, []*model.Project{})
		return
	}
	projects, err := s.meta.ListProjects(r.Context())
	if err != nil {
		slog.Error("list projects failed", "err", err)
		http.Error(w, "failed to list projects", http.StatusBadGateway)
		return
	}
	if projects == nil {
		projects = []*model.Project{}
	}
	writeJSON(w, projects)
}

func (s *Server) handleJiraBoards(w http.ResponseWriter, r *http.Request) {
	project := r.URL.Query().Get("project")
	if project == "" {
		http.Error(w, "project query param is required", http.StatusBadRequest)
		return
	}
	if s.meta == nil {
		writeJSON(w, []*model.Board{})
		return
	}
	boards, err := s.meta.ListBoards(r.Context(), project)
	if err != nil {
		slog.Error("list boards failed", "project", project, "err", err)
		http.Error(w, "failed to list boards", http.StatusBadGateway)
		return
	}
	if boards == nil {
		boards = []*model.Board{}
	}
	writeJSON(w, boards)
}

func (s *Server) handleJiraStatuses(w http.ResponseWriter, r *http.Request) {
	project := r.URL.Query().Get("project")
	if project == "" {
		http.Error(w, "project query param is required", http.StatusBadRequest)
		return
	}
	if s.meta == nil {
		writeJSON(w, []string{})
		return
	}
	statuses, err := s.meta.ListStatuses(r.Context(), project)
	if err != nil {
		slog.Error("list statuses failed", "project", project, "err", err)
		http.Error(w, "failed to list statuses", http.StatusBadGateway)
		return
	}
	if statuses == nil {
		statuses = []string{}
	}
	writeJSON(w, statuses)
}

func (s *Server) handleJiraAssignees(w http.ResponseWriter, r *http.Request) {
	project := r.URL.Query().Get("project")
	if project == "" {
		http.Error(w, "project query param is required", http.StatusBadRequest)
		return
	}
	if s.meta == nil {
		writeJSON(w, []*model.Assignee{})
		return
	}
	users, err := s.meta.ListAssignees(r.Context(), project)
	if err != nil {
		slog.Error("list assignees failed", "project", project, "err", err)
		http.Error(w, "failed to list assignees", http.StatusBadGateway)
		return
	}
	if users == nil {
		users = []*model.Assignee{}
	}
	writeJSON(w, users)
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}

func (s *Server) handleGetTicket(w http.ResponseWriter, r *http.Request) {
	key := r.PathValue("key")
	if key == "" {
		http.Error(w, "missing ticket key", http.StatusBadRequest)
		return
	}
	if s.detailer == nil {
		http.Error(w, "Jira not configured", http.StatusServiceUnavailable)
		return
	}
	detail, err := s.detailer.GetIssueDetail(r.Context(), key)
	if err != nil {
		slog.Error("get ticket detail failed", "key", key, "err", err)
		http.Error(w, "failed to fetch ticket detail", http.StatusBadGateway)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(detail)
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
			_, _ = fmt.Fprintf(w, "event: %s\ndata: %s\n\n", event.Type, event.Payload)
			flusher.Flush()

			if event.Type == "status" && (event.Payload == model.StatusDone || event.Payload == model.StatusFailed) {
				return
			}
		}
	}
}
