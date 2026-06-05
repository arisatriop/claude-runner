package store

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"log/slog"
	"os"
	"sync"
	"time"

	"github.com/arisatriop/claude-runner/internal/model"
	_ "modernc.org/sqlite"
)

type LogEvent struct {
	Type    string // "log", "status", "pr_url"
	Payload string
}

// Subscriber is the channel a live log consumer reads from.
type Subscriber chan LogEvent

// subscriber tracks one live consumer. dropped counts events skipped because the
// consumer's buffer was full; the count is surfaced to the consumer as an
// explicit marker once it catches up (see append), so slow readers are never
// silently lied to about completeness.
type subscriber struct {
	ch      Subscriber
	dropped int
}

type Store struct {
	mu          sync.RWMutex
	executions  map[string]*model.Execution
	ticketIndex map[string][]string // ticketID → []executionID
	history     map[string][]LogEvent
	subscribers map[string][]*subscriber
	db          *sql.DB
}

func New(dbPath string) *Store {
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		slog.Error("store: open sqlite", "err", err)
		os.Exit(1)
	}
	s := &Store{
		executions:  make(map[string]*model.Execution),
		ticketIndex: make(map[string][]string),
		history:     make(map[string][]LogEvent),
		subscribers: make(map[string][]*subscriber),
		db:          db,
	}
	s.initDB()
	s.loadFromDB()
	s.reconcileInterrupted()
	return s
}

// reconcileInterrupted marks executions that were still in flight when a
// previous process died as failed. Without this, a crash or hard kill leaves
// rows stuck in pending/queued/cloning/running forever, since the goroutine
// that would have advanced them no longer exists. Runs only at startup, before
// the server accepts traffic, so no locking is required.
func (s *Store) reconcileInterrupted() {
	const note = "error: execution interrupted by runner restart"
	for _, e := range s.executions {
		switch e.Status {
		case model.StatusPending, model.StatusQueued, model.StatusCloning, model.StatusRunning:
			e.Status = model.StatusFailed
			e.UpdatedAt = time.Now()
			s.persistExecution(e)
			for _, ev := range []LogEvent{
				{Type: "log", Payload: note},
				{Type: "status", Payload: model.StatusFailed},
			} {
				s.history[e.ID] = append(s.history[e.ID], ev)
				s.persistLog(e.ID, ev)
			}
		}
	}
}

func (s *Store) initDB() {
	_, err := s.db.Exec(`
		CREATE TABLE IF NOT EXISTS executions (
			id          TEXT PRIMARY KEY,
			data        TEXT NOT NULL,
			created_at  DATETIME NOT NULL
		);
		CREATE TABLE IF NOT EXISTS execution_logs (
			id           INTEGER PRIMARY KEY AUTOINCREMENT,
			execution_id TEXT NOT NULL,
			type         TEXT NOT NULL,
			payload      TEXT NOT NULL
		);
	`)
	if err != nil {
		slog.Error("store: init db", "err", err)
		os.Exit(1)
	}
}

func (s *Store) loadFromDB() {
	rows, err := s.db.Query(`SELECT data FROM executions ORDER BY created_at`)
	if err != nil {
		slog.Error("store: load executions", "err", err)
		return
	}
	defer rows.Close()
	for rows.Next() {
		var data string
		if err := rows.Scan(&data); err != nil {
			continue
		}
		var e model.Execution
		if err := json.Unmarshal([]byte(data), &e); err != nil {
			continue
		}
		s.executions[e.ID] = &e
		s.history[e.ID] = []LogEvent{}
		s.ticketIndex[e.TicketID] = append(s.ticketIndex[e.TicketID], e.ID)
	}

	logRows, err := s.db.Query(`SELECT execution_id, type, payload FROM execution_logs ORDER BY id`)
	if err != nil {
		slog.Error("store: load logs", "err", err)
		return
	}
	defer logRows.Close()
	for logRows.Next() {
		var execID, typ, payload string
		if err := logRows.Scan(&execID, &typ, &payload); err != nil {
			continue
		}
		s.history[execID] = append(s.history[execID], LogEvent{Type: typ, Payload: payload})
	}
}

// Save stores a copy of e. The store owns the copy from here on; callers may
// keep mutating their own struct without racing the run goroutine that advances
// the execution's status through the store.
func (s *Store) Save(e *model.Execution) {
	s.mu.Lock()
	defer s.mu.Unlock()
	cp := *e
	s.executions[cp.ID] = &cp
	s.history[cp.ID] = []LogEvent{}
	s.ticketIndex[cp.TicketID] = append(s.ticketIndex[cp.TicketID], cp.ID)
	s.persistExecution(&cp)
}

// GetByTicketID returns independent copies so callers can read/encode them
// without holding the lock or racing concurrent status updates.
func (s *Store) GetByTicketID(ticketID string) []*model.Execution {
	s.mu.RLock()
	defer s.mu.RUnlock()
	ids := s.ticketIndex[ticketID]
	result := make([]*model.Execution, 0, len(ids))
	for _, id := range ids {
		if e, ok := s.executions[id]; ok {
			cp := *e
			result = append(result, &cp)
		}
	}
	return result
}

// Get returns an independent copy, so the caller can read/encode it safely
// while a run goroutine concurrently updates the stored execution.
func (s *Store) Get(id string) (*model.Execution, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	e, ok := s.executions[id]
	if !ok {
		return nil, false
	}
	cp := *e
	return &cp, true
}

func (s *Store) UpdateStatus(id, status string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if e, ok := s.executions[id]; ok {
		e.Status = status
		e.UpdatedAt = time.Now()
		s.persistExecution(e)
	}
	s.append(id, LogEvent{Type: "status", Payload: status})
}

func (s *Store) SetPRURL(id, prURL string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if e, ok := s.executions[id]; ok {
		e.PRURL = prURL
		s.persistExecution(e)
	}
	s.append(id, LogEvent{Type: "pr_url", Payload: prURL})
}

func (s *Store) Publish(id string, event LogEvent) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.append(id, event)
}

// append stores the event in history, persists to DB, and broadcasts to live
// subscribers. A subscriber whose buffer is full has the event counted as
// dropped rather than blocking the whole store; once that consumer catches up,
// the next append delivers an explicit "N dropped" marker so it knows its log
// view had a gap. Must be called with s.mu held.
func (s *Store) append(id string, event LogEvent) {
	s.history[id] = append(s.history[id], event)
	s.persistLog(id, event)
	for _, sub := range s.subscribers[id] {
		if sub.dropped > 0 {
			marker := LogEvent{Type: "log", Payload: fmt.Sprintf("[runner] %d log line(s) dropped (slow consumer)", sub.dropped)}
			select {
			case sub.ch <- marker:
				sub.dropped = 0
			default:
				// Still full; keep counting and try again next time.
			}
		}
		select {
		case sub.ch <- event:
		default:
			sub.dropped++
		}
	}
}

// Subscribe registers a new subscriber and replays past events into the channel.
func (s *Store) Subscribe(id string) Subscriber {
	s.mu.Lock()
	defer s.mu.Unlock()
	past := s.history[id]
	ch := make(Subscriber, len(past)+64)
	for _, e := range past {
		ch <- e
	}
	s.subscribers[id] = append(s.subscribers[id], &subscriber{ch: ch})
	return ch
}

func (s *Store) Unsubscribe(id string, ch Subscriber) {
	s.mu.Lock()
	defer s.mu.Unlock()
	subs := s.subscribers[id]
	for i, sub := range subs {
		if sub.ch == ch {
			s.subscribers[id] = append(subs[:i], subs[i+1:]...)
			break
		}
	}
	close(ch)
}

func (s *Store) persistExecution(e *model.Execution) {
	data, err := json.Marshal(e)
	if err != nil {
		slog.Error("store: marshal execution", "id", e.ID, "err", err)
		return
	}
	if _, err := s.db.Exec(
		`INSERT INTO executions (id, data, created_at) VALUES (?, ?, ?)
		 ON CONFLICT(id) DO UPDATE SET data = excluded.data`,
		e.ID, string(data), e.CreatedAt,
	); err != nil {
		slog.Error("store: persist execution", "id", e.ID, "err", err)
	}
}

func (s *Store) persistLog(id string, event LogEvent) {
	if _, err := s.db.Exec(
		`INSERT INTO execution_logs (execution_id, type, payload) VALUES (?, ?, ?)`,
		id, event.Type, event.Payload,
	); err != nil {
		slog.Error("store: persist log", "id", id, "err", err)
	}
}
