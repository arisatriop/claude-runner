package store

import (
	"sync"

	"github.com/arisatriop/claude-runner/internal/model"
)

type LogEvent struct {
	Type    string // "log", "status", "pr_url"
	Payload string
}

type Subscriber chan LogEvent

type Store struct {
	mu          sync.RWMutex
	executions  map[string]*model.Execution
	history     map[string][]LogEvent
	subscribers map[string][]Subscriber
}

func New() *Store {
	return &Store{
		executions:  make(map[string]*model.Execution),
		history:     make(map[string][]LogEvent),
		subscribers: make(map[string][]Subscriber),
	}
}

func (s *Store) Save(e *model.Execution) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.executions[e.ID] = e
	s.history[e.ID] = []LogEvent{}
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
	}
	s.append(id, LogEvent{Type: "status", Payload: status})
}

func (s *Store) SetPRURL(id, prURL string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if e, ok := s.executions[id]; ok {
		e.PRURL = prURL
	}
	s.append(id, LogEvent{Type: "pr_url", Payload: prURL})
}

func (s *Store) Publish(id string, event LogEvent) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.append(id, event)
}

// append stores the event in history and broadcasts to live subscribers.
// Must be called with s.mu held.
func (s *Store) append(id string, event LogEvent) {
	s.history[id] = append(s.history[id], event)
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
