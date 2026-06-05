// Package handler holds the HTTP handlers for the execution API.
package handler

import (
	"context"

	"github.com/arisatriop/claude-runner/internal/broker"
	"github.com/arisatriop/claude-runner/internal/model"
)

// Service is the subset of core.Service the handlers depend on. Declaring it
// here (consumer-side) keeps the handlers decoupled from the concrete
// orchestration type and lets tests substitute a fake.
type Service interface {
	Save(ctx context.Context, e *model.Execution) error
	Get(ctx context.Context, id string) (*model.Execution, bool, error)
	GetByTicketID(ctx context.Context, ticketID string) ([]*model.Execution, error)
	UpdateStatus(id, status string)
	Subscribe(ctx context.Context, id string) (broker.Subscriber, error)
	Unsubscribe(id string, ch broker.Subscriber)
}

// TicketProvider resolves a free-form instruction from a ticket id. It is the
// optional input-provider seam: *jira.Client implements it, and the server uses
// it to populate a run's instruction when the request carried only a ticketId.
// A nil provider means no ticket source is configured.
type TicketProvider interface {
	Instruction(ctx context.Context, ticketID string) (string, error)
}
