// Package core is the orchestration layer. Service ties the persistence
// Repository and the in-memory Broker together behind one API that the HTTP
// handlers and the executor depend on. It owns the policy that every status,
// pr_url, and log event is both persisted (durable history) and broadcast (live
// stream) atomically from the caller's point of view.
package core

import (
	"context"
	"log/slog"

	"github.com/arisatriop/claude-runner/internal/broker"
	"github.com/arisatriop/claude-runner/internal/model"
	"github.com/arisatriop/claude-runner/internal/store"
)

type Service struct {
	repo   store.Repository
	broker *broker.Broker
}

func New(repo store.Repository, b *broker.Broker) *Service {
	return &Service{repo: repo, broker: b}
}

// Save persists a new execution. Called from the request path before the run is
// dispatched, so it carries the request context.
func (s *Service) Save(ctx context.Context, e *model.Execution) error {
	return s.repo.SaveExecution(ctx, e)
}

// Get returns the execution by id (independent copy from the store).
func (s *Service) Get(ctx context.Context, id string) (*model.Execution, bool, error) {
	return s.repo.GetExecution(ctx, id)
}

// GetByTicketID returns executions for a ticket.
func (s *Service) GetByTicketID(ctx context.Context, ticketID string) ([]*model.Execution, error) {
	return s.repo.ListByTicket(ctx, ticketID)
}

// GetAll returns up to limit executions across all tickets, newest first.
func (s *Service) GetAll(ctx context.Context, limit int) ([]*model.Execution, error) {
	return s.repo.ListAll(ctx, limit)
}

// UpdateStatus persists the new status and broadcasts a "status" event. The
// write uses a background context so it survives a cancelled/shutting-down run —
// a run being torn down must still record its terminal state.
func (s *Service) UpdateStatus(id, status string) {
	ctx := context.Background()
	if err := s.repo.UpdateStatus(ctx, id, status); err != nil {
		slog.Error("core: update status", "id", id, "err", err)
	}
	s.emit(ctx, id, model.LogEvent{Type: "status", Payload: status})
}

// SetPRURL persists the PR/MR URL and broadcasts a "pr_url" event.
func (s *Service) SetPRURL(id, prURL string) {
	ctx := context.Background()
	if err := s.repo.SetPRURL(ctx, id, prURL); err != nil {
		slog.Error("core: set pr_url", "id", id, "err", err)
	}
	s.emit(ctx, id, model.LogEvent{Type: "pr_url", Payload: prURL})
}

// Publish persists and broadcasts a log event.
func (s *Service) Publish(id string, ev model.LogEvent) {
	s.emit(context.Background(), id, ev)
}

// emit persists an event then fans it out to live subscribers. Persistence
// errors are logged, not returned: a single dropped log line must not abort the
// run that produced it.
func (s *Service) emit(ctx context.Context, id string, ev model.LogEvent) {
	if err := s.repo.AppendLog(ctx, id, ev); err != nil {
		slog.Error("core: append log", "id", id, "err", err)
	}
	s.broker.Publish(id, ev)
}

// Subscribe returns a live channel for an execution's logs, pre-seeded with the
// persisted history so a late subscriber still sees the whole run.
func (s *Service) Subscribe(ctx context.Context, id string) (broker.Subscriber, error) {
	history, err := s.repo.LogHistory(ctx, id)
	if err != nil {
		return nil, err
	}
	return s.broker.Subscribe(id, history), nil
}

func (s *Service) Unsubscribe(id string, ch broker.Subscriber) {
	s.broker.Unsubscribe(id, ch)
}

// ReconcileInterrupted marks runs left in-flight by a previous process as
// failed. Called once at startup, before serving traffic.
func (s *Service) ReconcileInterrupted(ctx context.Context) error {
	ids, err := s.repo.ReconcileInterrupted(ctx)
	if err != nil {
		return err
	}
	if len(ids) > 0 {
		slog.Warn("reconciled interrupted executions", "count", len(ids))
	}
	return nil
}
