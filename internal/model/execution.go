package model

import "time"

const (
	StatusPending = "pending"
	StatusQueued  = "queued"
	StatusCloning = "cloning"
	StatusRunning = "running"
	StatusDone    = "done"
	StatusFailed  = "failed"
)

type Prompt struct {
	Whats       []string `json:"whats"`
	Hows        []string `json:"hows"`
	Acceptances []string `json:"acceptances"`
}

type Execution struct {
	ID            string    `json:"id"`
	TicketID      string    `json:"ticketId"`
	RepoURL       string    `json:"repoUrl"`
	OriginBranch  string    `json:"originBranch"`
	FeatureBranch string    `json:"featureBranch"`
	Prompt        Prompt    `json:"prompt"`
	Status        string    `json:"status"`
	PRURL         string    `json:"prUrl,omitempty"`
	CreatedAt     time.Time `json:"createdAt"`
	UpdatedAt     time.Time `json:"updatedAt"`
}
