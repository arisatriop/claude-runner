// Package store is the persistence layer. It defines the Repository interface
// (the seam that lets the rest of the app stay independent of the storage
// engine — SQLite today, another backend later) and a SQLite implementation
// with a normalized, indexed schema.
//
// This package does persistence only: no in-memory execution cache and no
// pub/sub. Live log fan-out lives in internal/broker; orchestration that ties
// persistence and fan-out together lives in internal/core.
package store

import (
	"context"

	"github.com/arisatriop/claude-runner/internal/model"
)

// Repository persists executions and their log streams. All reads return
// independent values (never shared pointers), so callers can encode or mutate
// results without racing concurrent writers.
type Repository interface {
	// SaveExecution inserts a new execution (or replaces one with the same id).
	SaveExecution(ctx context.Context, e *model.Execution) error
	// GetExecution returns the execution by id; found is false if absent.
	GetExecution(ctx context.Context, id string) (e *model.Execution, found bool, err error)
	// ListByTicket returns executions for a ticket, oldest first.
	ListByTicket(ctx context.Context, ticketID string) ([]*model.Execution, error)
	// UpdateStatus sets status and updated_at for an execution.
	UpdateStatus(ctx context.Context, id, status string) error
	// SetPRURL records the opened PR/MR URL for an execution.
	SetPRURL(ctx context.Context, id, prURL string) error
	// AppendLog persists one log/status/pr_url event for an execution.
	AppendLog(ctx context.Context, id string, ev model.LogEvent) error
	// LogHistory returns all persisted events for an execution, in order.
	LogHistory(ctx context.Context, id string) ([]model.LogEvent, error)
	// ListAll returns the most recent executions across all tickets, newest first.
	ListAll(ctx context.Context, limit int) ([]*model.Execution, error)
	// ReconcileInterrupted marks executions left in a non-terminal state by a
	// previous (crashed/killed) process as failed, appending an explanatory log
	// and a status event to each. Returns the reconciled execution ids.
	ReconcileInterrupted(ctx context.Context) ([]string, error)
	// Close releases the underlying database handle.
	Close() error
}
