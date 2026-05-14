package store

import (
	"database/sql"
	"encoding/json"
	"log"
	"sync"
	"time"

	"github.com/arisatriop/claude-runner/internal/model"
	_ "modernc.org/sqlite"
)

type LogEvent struct {
	Type    string // "log", "status", "pr_url"
	Payload string
}

type Subscriber chan LogEvent

type Store struct {
	mu             sync.RWMutex
	executions     map[string]*model.Execution
	ticketIndex    map[string][]string // ticketID → []executionID
	history        map[string][]LogEvent
	subscribers    map[string][]Subscriber
	db             *sql.DB
}

func New(dbPath string) *Store {
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		log.Fatalf("store: open sqlite: %v", err)
	}
	s := &Store{
		executions:  make(map[string]*model.Execution),
		ticketIndex: make(map[string][]string),
		history:     make(map[string][]LogEvent),
		subscribers: make(map[string][]Subscriber),
		db:          db,
	}
	s.initDB()
	s.loadFromDB()
	return s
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
		log.Fatalf("store: init db: %v", err)
	}
}

func (s *Store) loadFromDB() {
	rows, err := s.db.Query(`SELECT data FROM executions ORDER BY created_at`)
	if err != nil {
		log.Printf("store: load executions: %v", err)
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
		log.Printf("store: load logs: %v", err)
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

func (s *Store) Save(e *model.Execution) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.executions[e.ID] = e
	s.history[e.ID] = []LogEvent{}
	s.ticketIndex[e.TicketID] = append(s.ticketIndex[e.TicketID], e.ID)
	s.persistExecution(e)
}

func (s *Store) GetByTicketID(ticketID string) []*model.Execution {
	s.mu.RLock()
	defer s.mu.RUnlock()
	ids := s.ticketIndex[ticketID]
	result := make([]*model.Execution, 0, len(ids))
	for _, id := range ids {
		if e, ok := s.executions[id]; ok {
			result = append(result, e)
		}
	}
	return result
}

func (s *Store) Get(id string) (*model.Execution, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	e, ok := s.executions[id]
	return e, ok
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

// append stores the event in history, persists to DB, and broadcasts to live subscribers.
// Must be called with s.mu held.
func (s *Store) append(id string, event LogEvent) {
	s.history[id] = append(s.history[id], event)
	s.persistLog(id, event)
	for _, ch := range s.subscribers[id] {
		select {
		case ch <- event:
		default:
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
	s.subscribers[id] = append(s.subscribers[id], ch)
	return ch
}

func (s *Store) Unsubscribe(id string, ch Subscriber) {
	s.mu.Lock()
	defer s.mu.Unlock()
	subs := s.subscribers[id]
	for i, sub := range subs {
		if sub == ch {
			s.subscribers[id] = append(subs[:i], subs[i+1:]...)
			break
		}
	}
	close(ch)
}

func (s *Store) persistExecution(e *model.Execution) {
	data, err := json.Marshal(e)
	if err != nil {
		return
	}
	s.db.Exec(
		`INSERT INTO executions (id, data, created_at) VALUES (?, ?, ?)
		 ON CONFLICT(id) DO UPDATE SET data = excluded.data`,
		e.ID, string(data), e.CreatedAt,
	)
}

func (s *Store) persistLog(id string, event LogEvent) {
	s.db.Exec(
		`INSERT INTO execution_logs (execution_id, type, payload) VALUES (?, ?, ?)`,
		id, event.Type, event.Payload,
	)
}
