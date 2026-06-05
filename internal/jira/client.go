// Package jira is the optional ticket input provider. When the server is
// configured with Jira credentials, a request that carries a ticketId but no
// instruction/prompt has its instruction populated from the ticket (summary +
// description). Configuration — including which custom field carries the repo
// URL — comes from config, never the environment directly.
package jira

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	neturl "net/url"
	"strings"
	"time"

	"github.com/arisatriop/claude-runner/internal/config"
	"github.com/arisatriop/claude-runner/internal/model"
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

type searchEnvelope struct {
	Issues []rawIssue `json:"issues"`
}

// SearchReady returns tickets whose Jira status matches readyStatus (case-insensitive).
// It fetches at most 50 results, newest first. Uses the v3 search/jql endpoint (POST).
func (c *Client) SearchReady(ctx context.Context, readyStatus string) ([]*model.ReadyTicket, error) {
	jql := fmt.Sprintf(`status = "%s" ORDER BY created DESC`,
		strings.ReplaceAll(readyStatus, `"`, `\"`))
	fields := []string{"summary"}
	if c.repoURLField != "" {
		fields = append(fields, c.repoURLField)
	}

	type searchReq struct {
		JQL        string   `json:"jql"`
		MaxResults int      `json:"maxResults"`
		Fields     []string `json:"fields"`
	}
	body, err := json.Marshal(searchReq{JQL: jql, MaxResults: 50, Fields: fields})
	if err != nil {
		return nil, err
	}

	endpoint := c.baseURL + "/rest/api/3/search/jql"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.SetBasicAuth(c.email, c.token)
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Content-Type", "application/json")

	resp, err := c.http.Do(req)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusOK {
		rb, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return nil, fmt.Errorf("jira: search ready returned %d: %s", resp.StatusCode, strings.TrimSpace(string(rb)))
	}

	var env searchEnvelope
	if err := json.NewDecoder(resp.Body).Decode(&env); err != nil {
		return nil, err
	}

	out := make([]*model.ReadyTicket, 0, len(env.Issues))
	for _, raw := range env.Issues {
		t := &model.ReadyTicket{Key: raw.Key}
		if s, ok := raw.Fields["summary"].(string); ok {
			t.Summary = s
		}
		if c.repoURLField != "" {
			if v, ok := raw.Fields[c.repoURLField]; ok && v != nil {
				if s, ok := v.(string); ok {
					t.RepoURL = s
				}
			}
		}
		out = append(out, t)
	}
	return out, nil
}

// SearchTickets searches Jira issues using the provided filters. When a numeric
// board id is given it queries that board's issues via the Agile API; otherwise
// it runs a JQL search scoped by project. Supported keys: project, board (numeric
// board id), status, assignee, text, sp_min.
func (c *Client) SearchTickets(ctx context.Context, filters map[string]string) ([]*model.Ticket, error) {
	var clauses []string
	if s := filters["status"]; s != "" {
		clauses = append(clauses, fmt.Sprintf(`status = "%s"`, jqlEscape(s)))
	}
	if a := filters["assignee"]; a != "" {
		clauses = append(clauses, fmt.Sprintf(`assignee = "%s"`, jqlEscape(a)))
	}
	if t := filters["text"]; t != "" {
		clauses = append(clauses, fmt.Sprintf(`text ~ "%s"`, jqlEscape(t)))
	}
	if sp := filters["sp_min"]; sp != "" {
		clauses = append(clauses, fmt.Sprintf(`cf[10016] >= %s`, jqlEscape(sp)))
	}

	fields := []string{"summary", "status", "assignee", "project", "customfield_10016"}
	if c.repoURLField != "" {
		fields = append(fields, c.repoURLField)
	}

	withOrder := func(j string) string {
		if j != "" {
			return j + " ORDER BY created DESC"
		}
		// Jira rejects unbounded JQL (just an ORDER BY). Use a safe default
		// clause to avoid HTTP 400 when no filters are provided.
		return "project IS NOT EMPTY ORDER BY created DESC"
	}

	// Board selected → query that board's issues (Agile API).
	if board := strings.TrimSpace(filters["board"]); isNumeric(board) {
		q := neturl.Values{}
		q.Set("jql", withOrder(strings.Join(clauses, " AND ")))
		q.Set("maxResults", "50")
		q.Set("fields", strings.Join(fields, ","))
		endpoint := fmt.Sprintf("%s/rest/agile/1.0/board/%s/issue?%s", c.baseURL, board, q.Encode())
		var env searchEnvelope
		if err := c.getJSON(ctx, endpoint, &env); err != nil {
			return nil, err
		}
		return c.parseIssues(env.Issues), nil
	}

	// Otherwise → JQL search scoped by project.
	if p := filters["project"]; p != "" {
		clauses = append([]string{fmt.Sprintf(`project = "%s"`, jqlEscape(p))}, clauses...)
	}

	type searchReqBody struct {
		JQL        string   `json:"jql"`
		MaxResults int      `json:"maxResults"`
		Fields     []string `json:"fields"`
	}
	body, err := json.Marshal(searchReqBody{JQL: withOrder(strings.Join(clauses, " AND ")), MaxResults: 50, Fields: fields})
	if err != nil {
		return nil, err
	}

	// /rest/api/2/search was removed by Atlassian (HTTP 410); use the v3 JQL search.
	endpoint := c.baseURL + "/rest/api/3/search/jql"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.SetBasicAuth(c.email, c.token)
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Content-Type", "application/json")

	resp, err := c.http.Do(req)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusOK {
		rb, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return nil, fmt.Errorf("jira: search tickets returned %d: %s", resp.StatusCode, strings.TrimSpace(string(rb)))
	}

	var env searchEnvelope
	if err := json.NewDecoder(resp.Body).Decode(&env); err != nil {
		return nil, err
	}
	return c.parseIssues(env.Issues), nil
}

// parseIssues converts raw Jira issues into model.Ticket values.
func (c *Client) parseIssues(issues []rawIssue) []*model.Ticket {
	out := make([]*model.Ticket, 0, len(issues))
	for _, raw := range issues {
		t := &model.Ticket{Key: raw.Key}
		if s, ok := raw.Fields["summary"].(string); ok {
			t.Summary = s
		}
		if status, ok := raw.Fields["status"].(map[string]any); ok {
			if name, ok := status["name"].(string); ok {
				t.Status = name
			}
		}
		if assignee, ok := raw.Fields["assignee"].(map[string]any); ok {
			if name, ok := assignee["displayName"].(string); ok {
				t.Assignee = name
			}
		}
		if project, ok := raw.Fields["project"].(map[string]any); ok {
			if k, ok := project["key"].(string); ok {
				t.Project = k
			}
		}
		if sp, ok := raw.Fields["customfield_10016"].(float64); ok {
			t.StoryPoints = sp
		}
		if c.repoURLField != "" {
			if v, ok := raw.Fields[c.repoURLField]; ok && v != nil {
				if s, ok := v.(string); ok {
					t.RepoURL = s
				}
			}
		}
		out = append(out, t)
	}
	return out
}

// getJSON performs an authenticated GET and decodes the JSON body into out.
func (c *Client) getJSON(ctx context.Context, url string, out any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	req.SetBasicAuth(c.email, c.token)
	req.Header.Set("Accept", "application/json")
	resp, err := c.http.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		rb, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return fmt.Errorf("jira: GET %s returned %d: %s", url, resp.StatusCode, strings.TrimSpace(string(rb)))
	}
	return json.NewDecoder(resp.Body).Decode(out)
}

// ListProjects returns all visible Jira projects (newest API, paginated endpoint).
func (c *Client) ListProjects(ctx context.Context) ([]*model.Project, error) {
	endpoint := c.baseURL + "/rest/api/2/project/search?maxResults=100&orderBy=name"
	var env struct {
		Values []struct {
			ID   string `json:"id"`
			Key  string `json:"key"`
			Name string `json:"name"`
		} `json:"values"`
	}
	if err := c.getJSON(ctx, endpoint, &env); err != nil {
		return nil, err
	}
	out := make([]*model.Project, 0, len(env.Values))
	for _, p := range env.Values {
		out = append(out, &model.Project{ID: p.ID, Key: p.Key, Name: p.Name})
	}
	return out, nil
}

// ListBoards returns the Agile boards belonging to a project.
func (c *Client) ListBoards(ctx context.Context, projectKeyOrID string) ([]*model.Board, error) {
	endpoint := fmt.Sprintf("%s/rest/agile/1.0/board?maxResults=100&projectKeyOrId=%s",
		c.baseURL, neturl.QueryEscape(projectKeyOrID))
	var env struct {
		Values []struct {
			ID   int    `json:"id"`
			Name string `json:"name"`
			Type string `json:"type"`
		} `json:"values"`
	}
	if err := c.getJSON(ctx, endpoint, &env); err != nil {
		return nil, err
	}
	out := make([]*model.Board, 0, len(env.Values))
	for _, b := range env.Values {
		out = append(out, &model.Board{ID: b.ID, Name: b.Name, Type: b.Type})
	}
	return out, nil
}

// ListStatuses returns the distinct status names available across a project's
// issue-type workflows.
func (c *Client) ListStatuses(ctx context.Context, projectKeyOrID string) ([]string, error) {
	endpoint := fmt.Sprintf("%s/rest/api/2/project/%s/statuses", c.baseURL, neturl.PathEscape(projectKeyOrID))
	var types []struct {
		Statuses []struct {
			Name string `json:"name"`
		} `json:"statuses"`
	}
	if err := c.getJSON(ctx, endpoint, &types); err != nil {
		return nil, err
	}
	seen := map[string]bool{}
	out := []string{}
	for _, t := range types {
		for _, s := range t.Statuses {
			if s.Name != "" && !seen[s.Name] {
				seen[s.Name] = true
				out = append(out, s.Name)
			}
		}
	}
	return out, nil
}

// ListAssignees returns users assignable to issues in a project.
func (c *Client) ListAssignees(ctx context.Context, projectKeyOrID string) ([]*model.Assignee, error) {
	endpoint := fmt.Sprintf("%s/rest/api/2/user/assignable/search?project=%s&maxResults=100",
		c.baseURL, neturl.QueryEscape(projectKeyOrID))
	var users []struct {
		AccountID   string `json:"accountId"`
		DisplayName string `json:"displayName"`
	}
	if err := c.getJSON(ctx, endpoint, &users); err != nil {
		return nil, err
	}
	out := make([]*model.Assignee, 0, len(users))
	for _, u := range users {
		if u.DisplayName == "" {
			continue
		}
		out = append(out, &model.Assignee{AccountID: u.AccountID, DisplayName: u.DisplayName})
	}
	return out, nil
}

// isNumeric reports whether s is a non-empty run of ASCII digits.
func isNumeric(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

// GetIssueDetail fetches a Jira issue with its full description, comments, and history.
func (c *Client) GetIssueDetail(ctx context.Context, key string) (*model.TicketDetail, error) {
	fields := "summary,description,status,assignee,project,comment,customfield_10016"
	if c.repoURLField != "" {
		fields += "," + c.repoURLField
	}
	url := fmt.Sprintf("%s/rest/api/2/issue/%s?expand=changelog&fields=%s", c.baseURL, key, fields)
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
		return nil, fmt.Errorf("jira: GET issue detail %s returned %d", key, resp.StatusCode)
	}

	type histItem struct {
		Field      string `json:"field"`
		FromString string `json:"fromString"`
		ToString   string `json:"toString"`
	}
	type histEntry struct {
		Author struct {
			DisplayName string `json:"displayName"`
		} `json:"author"`
		Created string     `json:"created"`
		Items   []histItem `json:"items"`
	}
	var raw struct {
		Key       string         `json:"key"`
		Fields    map[string]any `json:"fields"`
		Changelog struct {
			Histories []histEntry `json:"histories"`
		} `json:"changelog"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&raw); err != nil {
		return nil, err
	}

	d := &model.TicketDetail{Key: raw.Key, Comments: []model.TicketComment{}, History: []model.TicketHistory{}}

	if s, ok := raw.Fields["summary"].(string); ok {
		d.Summary = s
	}
	if s, ok := raw.Fields["description"].(string); ok {
		d.Description = s
	}
	if status, ok := raw.Fields["status"].(map[string]any); ok {
		if name, ok := status["name"].(string); ok {
			d.Status = name
		}
	}
	if assignee, ok := raw.Fields["assignee"].(map[string]any); ok {
		if name, ok := assignee["displayName"].(string); ok {
			d.Assignee = name
		}
	}
	if project, ok := raw.Fields["project"].(map[string]any); ok {
		if k, ok := project["key"].(string); ok {
			d.Project = k
		}
	}
	if sp, ok := raw.Fields["customfield_10016"].(float64); ok {
		d.StoryPoints = sp
	}
	if c.repoURLField != "" {
		if v, ok := raw.Fields[c.repoURLField]; ok && v != nil {
			if s, ok := v.(string); ok {
				d.RepoURL = s
			}
		}
	}

	// Parse comments
	if cf, ok := raw.Fields["comment"].(map[string]any); ok {
		if list, ok := cf["comments"].([]any); ok {
			for _, item := range list {
				cm, ok := item.(map[string]any)
				if !ok {
					continue
				}
				tc := model.TicketComment{}
				if author, ok := cm["author"].(map[string]any); ok {
					if name, ok := author["displayName"].(string); ok {
						tc.Author = name
					}
				}
				if body, ok := cm["body"].(string); ok {
					tc.Body = body
				}
				if created, ok := cm["created"].(string); ok {
					tc.Created = created
				}
				d.Comments = append(d.Comments, tc)
			}
		}
	}

	// Parse changelog
	for _, h := range raw.Changelog.Histories {
		th := model.TicketHistory{
			Author:  h.Author.DisplayName,
			Created: h.Created,
			Items:   []model.TicketHistoryItem{},
		}
		for _, item := range h.Items {
			th.Items = append(th.Items, model.TicketHistoryItem{
				Field: item.Field,
				From:  item.FromString,
				To:    item.ToString,
			})
		}
		d.History = append(d.History, th)
	}

	return d, nil
}

func jqlEscape(s string) string {
	return strings.ReplaceAll(s, `"`, `\"`)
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
