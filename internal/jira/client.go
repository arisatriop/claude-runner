// Package jira is an optional ticket input provider. It is not wired into the
// server yet (see ARCHITECTURE-AUDIT A8); it will populate a run's instruction
// from a ticket once the input-provider seam lands. Configuration — including
// which custom field carries the repo URL — comes from config, never the
// environment directly.
package jira

import (
	"encoding/json"
	"fmt"
	"net/http"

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
		http:         &http.Client{},
	}
}

type Issue struct {
	Key    string `json:"key"`
	Fields struct {
		Summary string `json:"summary"`
		RepoURL string
	} `json:"fields"`
}

type rawIssue struct {
	Key    string         `json:"key"`
	Fields map[string]any `json:"fields"`
}

func (c *Client) GetIssue(ticketID string) (*Issue, error) {
	url := fmt.Sprintf("%s/rest/api/2/issue/%s", c.baseURL, ticketID)
	req, err := http.NewRequest(http.MethodGet, url, nil)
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
	if c.repoURLField != "" {
		if v, ok := raw.Fields[c.repoURLField]; ok && v != nil {
			if s, ok := v.(string); ok {
				issue.Fields.RepoURL = s
			}
		}
	}
	return issue, nil
}
