// Package config is the single source of truth for runtime configuration.
//
// Every tunable the service reads from the environment is loaded and validated
// once here, at startup, then passed to the components that need it via
// dependency injection. Nothing else in the codebase should call os.Getenv —
// that keeps configuration discoverable (one struct), testable (no global
// state), and validated in one place instead of scattered across packages.
package config

import (
	"bufio"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// Defaults applied when the corresponding variable is unset.
const (
	defaultPort             = "8081"
	defaultDBPath           = "claude-runner.db"
	defaultWorkspacesDir    = "~/workspaces"
	defaultMaxConcurrent    = 3
	defaultClaudeTimeout    = 30 * time.Minute
	defaultJiraRepoURLField  = "customfield_10100"
	defaultJiraReadyStatus   = "Awaiting for AI Agent"
)

// Config holds all runtime configuration, loaded once at startup.
type Config struct {
	// Server
	Port     string // HTTP listen port
	APIToken string // shared bearer token; empty disables auth (warned at startup)

	// Storage & workspaces
	DBPath        string // SQLite database file path
	WorkspacesDir string // absolute dir where repos are cloned (~ expanded)

	// Execution
	MaxConcurrent int           // max executions running at once
	ClaudeTimeout time.Duration // per-run wall-clock bound for the claude CLI
	ClaudeModel   string        // pins the claude CLI model; empty uses its default

	// Credentials injected into runs
	GitHubToken   string // used for git auth (credential helper) and `gh`
	DatabaseURLRO string // read-only DB URL exposed to the task's workspace

	// Jira (optional ticket input provider)
	JiraBaseURL  string
	JiraEmail    string
	JiraAPIToken string
	// JiraRepoURLField is the Jira custom field id that holds a ticket's repo URL.
	// Defaults to customfield_10100; override per-instance with JIRA_REPO_URL_FIELD.
	JiraRepoURLField string
	// JiraReadyStatus is the Jira status label that marks a ticket as ready for AI
	// execution. Matching is case-insensitive. Defaults to "Awaiting for AI Agent".
	JiraReadyStatus string
}

// Load reads optional .env files (without overriding already-set process env),
// then builds a Config from the environment with defaults applied. It does not
// validate; call Validate separately so callers can decide how to react.
func Load(envFiles ...string) *Config {
	for _, f := range envFiles {
		loadEnvFile(f)
	}

	cfg := &Config{
		Port:             getenv("PORT", defaultPort),
		APIToken:         os.Getenv("API_TOKEN"),
		DBPath:           getenv("DB_PATH", defaultDBPath),
		WorkspacesDir:    expandHome(getenv("WORKSPACES_DIR", defaultWorkspacesDir)),
		MaxConcurrent:    defaultMaxConcurrent,
		ClaudeTimeout:    parseDuration(os.Getenv("CLAUDE_TIMEOUT"), defaultClaudeTimeout),
		ClaudeModel:      firstNonEmpty(os.Getenv("CLAUDE_MODEL"), os.Getenv("ANTHROPIC_MODEL")),
		GitHubToken:      os.Getenv("GITHUB_TOKEN"),
		DatabaseURLRO:    os.Getenv("DATABASE_URL_RO"),
		JiraBaseURL:      os.Getenv("JIRA_BASE_URL"),
		JiraEmail:        os.Getenv("JIRA_EMAIL"),
		JiraAPIToken:     os.Getenv("JIRA_API_TOKEN"),
		JiraRepoURLField: getenv("JIRA_REPO_URL_FIELD", defaultJiraRepoURLField),
		JiraReadyStatus:  getenv("JIRA_READY_STATUS", defaultJiraReadyStatus),
	}
	return cfg
}

// Validate reports configuration errors that should stop startup. It is
// intentionally lenient about credentials (a server with no GitHub token still
// boots; runs that need it simply fail) and only rejects values that would make
// the process itself unusable.
func (c *Config) Validate() error {
	if c.Port == "" {
		return fmt.Errorf("PORT must not be empty")
	}
	if c.DBPath == "" {
		return fmt.Errorf("DB_PATH must not be empty")
	}
	if c.WorkspacesDir == "" {
		return fmt.Errorf("WORKSPACES_DIR must not be empty")
	}
	if c.MaxConcurrent < 1 {
		return fmt.Errorf("MaxConcurrent must be >= 1, got %d", c.MaxConcurrent)
	}
	if c.ClaudeTimeout <= 0 {
		return fmt.Errorf("ClaudeTimeout must be > 0, got %s", c.ClaudeTimeout)
	}
	return nil
}

// AuthEnabled reports whether bearer-token auth is active.
func (c *Config) AuthEnabled() bool { return c.APIToken != "" }

// loadEnvFile applies KEY=VALUE lines from path into the process environment,
// never overriding a variable already set. Missing files are ignored so .env is
// optional. This is the hand-rolled loader (no extra dependency) that previously
// lived in main.
func loadEnvFile(path string) {
	f, err := os.Open(path)
	if err != nil {
		return
	}
	defer func() { _ = f.Close() }()

	scanner := bufio.NewScanner(f)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		k, v, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		if os.Getenv(k) == "" {
			_ = os.Setenv(k, v)
		}
	}
}

func getenv(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if v != "" {
			return v
		}
	}
	return ""
}

func parseDuration(v string, fallback time.Duration) time.Duration {
	if v != "" {
		if d, err := time.ParseDuration(v); err == nil && d > 0 {
			return d
		}
	}
	return fallback
}

// expandHome resolves a leading ~/ against the current user's home directory.
func expandHome(dir string) string {
	if strings.HasPrefix(dir, "~/") {
		if home, err := os.UserHomeDir(); err == nil {
			return filepath.Join(home, dir[2:])
		}
	}
	return dir
}
