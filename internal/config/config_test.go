package config

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestLoad_Defaults(t *testing.T) {
	// No env vars set for these keys → defaults apply. (t.Setenv ensures the
	// process env is restored after the test.)
	for _, k := range []string{"PORT", "DB_PATH", "WORKSPACES_DIR", "CLAUDE_TIMEOUT", "API_TOKEN"} {
		t.Setenv(k, "")
	}

	cfg := Load()
	if cfg.Port != defaultPort {
		t.Errorf("Port = %q, want %q", cfg.Port, defaultPort)
	}
	if cfg.DBPath != defaultDBPath {
		t.Errorf("DBPath = %q, want %q", cfg.DBPath, defaultDBPath)
	}
	if cfg.ClaudeTimeout != defaultClaudeTimeout {
		t.Errorf("ClaudeTimeout = %s, want %s", cfg.ClaudeTimeout, defaultClaudeTimeout)
	}
	if cfg.MaxConcurrent != defaultMaxConcurrent {
		t.Errorf("MaxConcurrent = %d, want %d", cfg.MaxConcurrent, defaultMaxConcurrent)
	}
	if cfg.AuthEnabled() {
		t.Error("AuthEnabled() = true, want false when API_TOKEN unset")
	}
}

func TestLoad_OverridesAndModelPrecedence(t *testing.T) {
	t.Setenv("PORT", "9000")
	t.Setenv("CLAUDE_TIMEOUT", "45m")
	t.Setenv("API_TOKEN", "secret")
	t.Setenv("CLAUDE_MODEL", "claude-opus-4-8")
	t.Setenv("ANTHROPIC_MODEL", "claude-sonnet-4-6")

	cfg := Load()
	if cfg.Port != "9000" {
		t.Errorf("Port = %q, want 9000", cfg.Port)
	}
	if cfg.ClaudeTimeout != 45*time.Minute {
		t.Errorf("ClaudeTimeout = %s, want 45m", cfg.ClaudeTimeout)
	}
	if !cfg.AuthEnabled() {
		t.Error("AuthEnabled() = false, want true when API_TOKEN set")
	}
	if cfg.ClaudeModel != "claude-opus-4-8" {
		t.Errorf("ClaudeModel = %q, want CLAUDE_MODEL to win over ANTHROPIC_MODEL", cfg.ClaudeModel)
	}
}

func TestLoad_InvalidTimeoutFallsBack(t *testing.T) {
	t.Setenv("CLAUDE_TIMEOUT", "not-a-duration")
	if got := Load().ClaudeTimeout; got != defaultClaudeTimeout {
		t.Errorf("ClaudeTimeout = %s, want fallback %s", got, defaultClaudeTimeout)
	}
}

func TestValidate(t *testing.T) {
	base := func() *Config {
		return &Config{Port: "8081", DBPath: "x.db", WorkspacesDir: "/tmp/ws", MaxConcurrent: 1, ClaudeTimeout: time.Minute}
	}
	if err := base().Validate(); err != nil {
		t.Fatalf("valid config rejected: %v", err)
	}

	bad := base()
	bad.MaxConcurrent = 0
	if err := bad.Validate(); err == nil {
		t.Error("Validate accepted MaxConcurrent=0")
	}

	bad = base()
	bad.Port = ""
	if err := bad.Validate(); err == nil {
		t.Error("Validate accepted empty Port")
	}
}

func TestLoadEnvFile(t *testing.T) {
	dir := t.TempDir()
	envPath := filepath.Join(dir, ".env")
	if err := os.WriteFile(envPath, []byte("PORT=7777\n# a comment\n\nDB_PATH=from-file.db\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	// Ensure these are unset so the file values take effect.
	t.Setenv("PORT", "")
	t.Setenv("DB_PATH", "")

	cfg := Load(envPath)
	if cfg.Port != "7777" {
		t.Errorf("Port = %q, want 7777 from .env file", cfg.Port)
	}
	if cfg.DBPath != "from-file.db" {
		t.Errorf("DBPath = %q, want from-file.db", cfg.DBPath)
	}
}
