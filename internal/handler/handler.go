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
	GetAll(ctx context.Context, limit int) ([]*model.Execution, error)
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

// TicketLister lists tickets whose status matches the configured ready-status so
// the board UI can surface them as candidates for AI execution.
// A nil lister means no ticket source is configured.
type TicketLister interface {
	SearchReady(ctx context.Context, readyStatus string) ([]*model.ReadyTicket, error)
}

// TicketSearcher searches Jira issues with optional filter criteria.
// A nil searcher means no ticket source is configured.
type TicketSearcher interface {
	SearchTickets(ctx context.Context, filters map[string]string) ([]*model.Ticket, error)
}

// TicketDetailer fetches full Jira issue details including description, comments, and history.
// A nil detailer means no ticket source is configured.
type TicketDetailer interface {
	GetIssueDetail(ctx context.Context, key string) (*model.TicketDetail, error)
}

// JiraMetadata supplies the cascading filter options for the ticket browser:
// projects, then the boards in a project, then the statuses in a project.
// A nil provider means no ticket source is configured.
type JiraMetadata interface {
	ListProjects(ctx context.Context) ([]*model.Project, error)
	ListBoards(ctx context.Context, projectKeyOrID string) ([]*model.Board, error)
	ListStatuses(ctx context.Context, projectKeyOrID string) ([]string, error)
	ListAssignees(ctx context.Context, projectKeyOrID string) ([]*model.Assignee, error)
}
