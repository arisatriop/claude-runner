package jira

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
)

// customFieldRepoURL is the Jira custom field ID for repo_url.
// Find the actual ID via: GET /rest/api/2/field
const customFieldRepoURL = "customfield_10100"

type Client struct {
	baseURL string
	email   string
	token   string
	http    *http.Client
}

func New() *Client {
	return &Client{
		baseURL: os.Getenv("JIRA_BASE_URL"),
		email:   os.Getenv("JIRA_EMAIL"),
		token:   os.Getenv("JIRA_API_TOKEN"),
		http:    &http.Client{},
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
	Key    string                 `json:"key"`
	Fields map[string]interface{} `json:"fields"`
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
	defer resp.Body.Close()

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
	if v, ok := raw.Fields[customFieldRepoURL]; ok && v != nil {
		if s, ok := v.(string); ok {
			issue.Fields.RepoURL = s
		}
	}
	return issue, nil
}
