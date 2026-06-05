package model

import (
	"strings"
	"time"
)

const (
	StatusPending = "pending"
	StatusQueued  = "queued"
	StatusCloning = "cloning"
	StatusRunning = "running"
	StatusDone    = "done"
	StatusFailed  = "failed"
)

// LogEvent is a single line of run output or a lifecycle marker. Type is one of
// "log", "status", or "pr_url"; Payload is the line text or the new value.
type LogEvent struct {
	Type    string
	Payload string
}

type Prompt struct {
	Whats       []string `json:"whats"`
	Hows        []string `json:"hows"`
	Acceptances []string `json:"acceptances"`
}

type Execution struct {
	ID string `json:"id"`
	// TicketID is optional metadata. When set (and a ticket provider is
	// configured), the run also posts status to the ticket; when empty, those
	// steps are skipped.
	TicketID      string `json:"ticketId,omitempty"`
	RepoURL       string `json:"repoUrl"`
	OriginBranch  string `json:"originBranch"`
	FeatureBranch string `json:"featureBranch"`
	// Instruction is a free-form description of the work. Either Instruction or a
	// structured Prompt (or both) must be provided.
	Instruction string    `json:"instruction,omitempty"`
	Prompt      Prompt    `json:"prompt"`
	Status      string    `json:"status"`
	PRURL       string    `json:"prUrl,omitempty"`
	CreatedAt   time.Time `json:"createdAt"`
	UpdatedAt   time.Time `json:"updatedAt"`
}

// ReadyTicket is a Jira ticket whose status matches the configured ready-status,
// surfaced in the board UI as a candidate for AI execution.
type ReadyTicket struct {
	Key     string `json:"key"`
	Summary string `json:"summary"`
	RepoURL string `json:"repoUrl,omitempty"`
}

// Project is a Jira project, surfaced in the ticket-browser project filter.
type Project struct {
	ID   string `json:"id"`
	Key  string `json:"key"`
	Name string `json:"name"`
}

// Board is a Jira Agile board belonging to a project.
type Board struct {
	ID   int    `json:"id"`
	Name string `json:"name"`
	Type string `json:"type,omitempty"`
}

// Assignee is a Jira user assignable to issues in a project. AccountID is used
// for JQL filtering (display-name matching was removed from Jira Cloud).
type Assignee struct {
	AccountID   string `json:"accountId"`
	DisplayName string `json:"displayName"`
}

// Ticket is a Jira issue returned by the ticket browser search.
type Ticket struct {
	Key         string  `json:"key"`
	Summary     string  `json:"summary"`
	Status      string  `json:"status"`
	Assignee    string  `json:"assignee,omitempty"`
	Project     string  `json:"project"`
	RepoURL     string  `json:"repoUrl,omitempty"`
	StoryPoints float64 `json:"storyPoints,omitempty"`
}

// TicketDetail extends Ticket with full description, comments, and change history.
type TicketDetail struct {
	Key         string          `json:"key"`
	Summary     string          `json:"summary"`
	Status      string          `json:"status"`
	Assignee    string          `json:"assignee,omitempty"`
	Project     string          `json:"project"`
	RepoURL     string          `json:"repoUrl,omitempty"`
	StoryPoints float64         `json:"storyPoints,omitempty"`
	Description string          `json:"description"`
	Comments    []TicketComment `json:"comments"`
	History     []TicketHistory `json:"history"`
}

// TicketComment is a single Jira issue comment.
type TicketComment struct {
	Author  string `json:"author"`
	Body    string `json:"body"`
	Created string `json:"created"`
}

// TicketHistory is a single Jira changelog entry.
type TicketHistory struct {
	Author  string              `json:"author"`
	Created string              `json:"created"`
	Items   []TicketHistoryItem `json:"items"`
}

// TicketHistoryItem is one field change within a changelog entry.
type TicketHistoryItem struct {
	Field string `json:"field"`
	From  string `json:"from"`
	To    string `json:"to"`
}

// HasPrompt reports whether the structured prompt carries any non-blank content.
func (p Prompt) HasPrompt() bool {
	for _, items := range [][]string{p.Whats, p.Hows, p.Acceptances} {
		for _, s := range items {
			if strings.TrimSpace(s) != "" {
				return true
			}
		}
	}
	return false
}
