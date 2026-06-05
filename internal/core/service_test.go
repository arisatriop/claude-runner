package core

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/arisatriop/claude-runner/internal/broker"
	"github.com/arisatriop/claude-runner/internal/model"
	"github.com/arisatriop/claude-runner/internal/store"
)

func newService(t *testing.T) *Service {
	t.Helper()
	repo, err := store.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { repo.Close() })
	return New(repo, broker.New())
}

// TestService_EventsArePersistedAndBroadcast checks the core policy: a status
// change is both persisted (visible to a late subscriber via replay) and pushed
// to a live subscriber.
func TestService_EventsArePersistedAndBroadcast(t *testing.T) {
	ctx := context.Background()
	svc := newService(t)
	svc.Save(ctx, &model.Execution{ID: "id-1", TicketID: "T", Status: model.StatusPending, CreatedAt: time.Now(), UpdatedAt: time.Now()})

	// Live subscriber connected before the update.
	live, err := svc.Subscribe(ctx, "id-1")
	if err != nil {
		t.Fatal(err)
	}
	svc.UpdateStatus("id-1", model.StatusRunning)

	select {
	case ev := <-live:
		if ev.Type != "status" || ev.Payload != model.StatusRunning {
			t.Errorf("live event = %+v, want status/running", ev)
		}
	default:
		t.Fatal("live subscriber received no event")
	}

	// Persisted: a late subscriber replays the status event.
	late, err := svc.Subscribe(ctx, "id-1")
	if err != nil {
		t.Fatal(err)
	}
	var sawStatus bool
	for {
		select {
		case ev := <-late:
			if ev.Type == "status" && ev.Payload == model.StatusRunning {
				sawStatus = true
			}
			continue
		default:
		}
		break
	}
	if !sawStatus {
		t.Error("late subscriber did not replay the persisted status event")
	}

	// And the execution row reflects the new status.
	got, ok, _ := svc.Get(ctx, "id-1")
	if !ok || got.Status != model.StatusRunning {
		t.Errorf("Get status = %v ok=%v, want running", got, ok)
	}
}
