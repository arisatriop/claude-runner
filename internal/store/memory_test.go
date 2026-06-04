package store

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/arisatriop/claude-runner/internal/model"
)

func newTestStore(t *testing.T) (*Store, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "test.db")
	return New(path), path
}

func TestStore_SaveAndGet(t *testing.T) {
	s, _ := newTestStore(t)
	e := &model.Execution{
		ID:        "id-1",
		TicketID:  "T-1",
		Status:    model.StatusPending,
		CreatedAt: time.Now(),
	}
	s.Save(e)

	got, ok := s.Get("id-1")
	if !ok {
		t.Fatal("Get returned ok=false for a saved execution")
	}
	if got.ID != "id-1" || got.TicketID != "T-1" {
		t.Errorf("Get returned wrong execution: %+v", got)
	}

	if _, ok := s.Get("missing"); ok {
		t.Error("Get returned ok=true for an unknown id")
	}

	byTicket := s.GetByTicketID("T-1")
	if len(byTicket) != 1 || byTicket[0].ID != "id-1" {
		t.Errorf("GetByTicketID = %+v, want one execution id-1", byTicket)
	}
}

func TestStore_UpdateStatusAndPRURL(t *testing.T) {
	s, _ := newTestStore(t)
	e := &model.Execution{ID: "id-2", TicketID: "T-2", Status: model.StatusPending, CreatedAt: time.Now()}
	s.Save(e)

	s.UpdateStatus("id-2", model.StatusRunning)
	s.SetPRURL("id-2", "https://github.com/o/r/pull/1")

	got, _ := s.Get("id-2")
	if got.Status != model.StatusRunning {
		t.Errorf("status = %q, want %q", got.Status, model.StatusRunning)
	}
	if got.PRURL != "https://github.com/o/r/pull/1" {
		t.Errorf("prURL = %q, want the set value", got.PRURL)
	}
}

// TestStore_PersistsAcrossReopen proves the SQLite layer actually persists:
// a brand-new Store opened on the same file must see prior executions and logs.
func TestStore_PersistsAcrossReopen(t *testing.T) {
	path := filepath.Join(t.TempDir(), "test.db")

	s1 := New(path)
	s1.Save(&model.Execution{ID: "id-3", TicketID: "T-3", Status: model.StatusPending, CreatedAt: time.Now()})
	s1.UpdateStatus("id-3", model.StatusRunning)
	s1.SetPRURL("id-3", "https://github.com/o/r/pull/7")

	s2 := New(path)
	got, ok := s2.Get("id-3")
	if !ok {
		t.Fatal("reopened store does not see the saved execution")
	}
	if got.Status != model.StatusRunning {
		t.Errorf("reopened status = %q, want %q", got.Status, model.StatusRunning)
	}
	if got.PRURL != "https://github.com/o/r/pull/7" {
		t.Errorf("reopened prURL = %q, want the persisted value", got.PRURL)
	}

	// History (status + pr_url events) must survive the reopen and be replayed.
	events := drain(s2.Subscribe("id-3"))
	if len(events) < 2 {
		t.Errorf("expected at least the status + pr_url events replayed, got %d: %+v", len(events), events)
	}
}

// drain reads all buffered events currently in the channel without blocking.
func drain(ch Subscriber) []LogEvent {
	var out []LogEvent
	for {
		select {
		case e := <-ch:
			out = append(out, e)
		default:
			return out
		}
	}
}
