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
