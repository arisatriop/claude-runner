// Package jira is the optional ticket input provider. When the server is
// configured with Jira credentials, a request that carries a ticketId but no
// instruction/prompt has its instruction populated from the ticket (summary +
// description). Configuration — including which custom field carries the repo
// URL — comes from config, never the environment directly.
package jira

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/arisatriop/claude-runner/internal/config"
)

type Client struct {
	baseURL      string
	email        string
	token        string
	repoURLField string // Jira custom field id holding the repo URL
	http         *http.Client
}

func New(cfg *config.Config) *Client {
	return &Client{
		baseURL:      cfg.JiraBaseURL,
		email:        cfg.JiraEmail,
		token:        cfg.JiraAPIToken,
		repoURLField: cfg.JiraRepoURLField,
		http:         &http.Client{Timeout: 15 * time.Second},
	}
}

type Issue struct {
	Key    string `json:"key"`
	Fields struct {
		Summary     string `json:"summary"`
		Description string
		RepoURL     string
	} `json:"fields"`
}

type rawIssue struct {
	Key    string         `json:"key"`
	Fields map[string]any `json:"fields"`
}

// Instruction fetches the ticket and renders a free-form instruction from its
// summary and description. Used to populate a run's instruction when the request
// supplied only a ticketId.
func (c *Client) Instruction(ctx context.Context, ticketID string) (string, error) {
	issue, err := c.GetIssue(ctx, ticketID)
	if err != nil {
		return "", err
	}
	var b strings.Builder
	if issue.Fields.Summary != "" {
		fmt.Fprintf(&b, "%s: %s\n", issue.Key, issue.Fields.Summary)
	}
	if issue.Fields.Description != "" {
		fmt.Fprintf(&b, "\n%s\n", strings.TrimSpace(issue.Fields.Description))
	}
	return strings.TrimSpace(b.String()), nil
}

func (c *Client) GetIssue(ctx context.Context, ticketID string) (*Issue, error) {
	url := fmt.Sprintf("%s/rest/api/2/issue/%s", c.baseURL, ticketID)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	req.SetBasicAuth(c.email, c.token)
	req.Header.Set("Accept", "application/json")

	resp, err := c.http.Do(req)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("jira: GET issue %s returned %d", ticketID, resp.StatusCode)
	}

	var raw rawIssue
	if err := json.NewDecoder(resp.Body).Decode(&raw); err != nil {
		return nil, err
	}

	issue := &Issue{Key: raw.Key}
	if s, ok := raw.Fields["summary"].(string); ok {
		issue.Fields.Summary = s
	}
	// The v2 API returns description as plain text; ignore non-string (ADF) shapes.
	if s, ok := raw.Fields["description"].(string); ok {
		issue.Fields.Description = s
	}
	if c.repoURLField != "" {
		if v, ok := raw.Fields[c.repoURLField]; ok && v != nil {
			if s, ok := v.(string); ok {
				issue.Fields.RepoURL = s
			}
		}
	}
	return issue, nil
}
