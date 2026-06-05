package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/arisatriop/claude-runner/internal/model"
	_ "modernc.org/sqlite"
)

// SQLite is the Repository backed by a single SQLite file.
type SQLite struct {
	db *sql.DB
}

// nonTerminal are the states an execution can be left in when a process dies
// mid-run; reconciliation rewrites them to failed on the next startup.
var nonTerminal = []string{
	model.StatusPending, model.StatusQueued, model.StatusCloning, model.StatusRunning,
}

// Open opens (creating if needed) the SQLite database at path, applies the
// schema, and migrates any legacy blob-schema rows. The returned *SQLite
// satisfies Repository.
func Open(path string) (*SQLite, error) {
	db, err := sql.Open("sqlite", path)
	if err != nil {
		return nil, fmt.Errorf("store: open sqlite: %w", err)
	}
	s := &SQLite{db: db}
	if err := s.migrate(); err != nil {
		_ = db.Close()
		return nil, err
	}
	return s, nil
}

func (s *SQLite) Close() error { return s.db.Close() }

// migrate creates the normalized schema and, if a legacy `executions` table
// (single JSON `data` column) is present, copies its rows into the new shape
// before dropping it. This preserves history written by pre-Phase-3 versions.
func (s *SQLite) migrate() error {
	legacy, err := s.hasLegacySchema()
	if err != nil {
		return err
	}
	if legacy {
		if err := s.migrateLegacyExecutions(); err != nil {
			return fmt.Errorf("store: migrate legacy schema: %w", err)
		}
	}

	_, err = s.db.Exec(`
		CREATE TABLE IF NOT EXISTS executions (
			id             TEXT PRIMARY KEY,
			ticket_id      TEXT NOT NULL DEFAULT '',
			repo_url       TEXT NOT NULL DEFAULT '',
			origin_branch  TEXT NOT NULL DEFAULT '',
			feature_branch TEXT NOT NULL DEFAULT '',
			instruction    TEXT NOT NULL DEFAULT '',
			prompt         TEXT NOT NULL DEFAULT '{}',
			status         TEXT NOT NULL,
			pr_url         TEXT NOT NULL DEFAULT '',
			created_at     DATETIME NOT NULL,
			updated_at     DATETIME NOT NULL
		);
		CREATE INDEX IF NOT EXISTS idx_executions_ticket ON executions(ticket_id);
		CREATE INDEX IF NOT EXISTS idx_executions_status ON executions(status);

		CREATE TABLE IF NOT EXISTS execution_logs (
			id           INTEGER PRIMARY KEY AUTOINCREMENT,
			execution_id TEXT NOT NULL,
			type         TEXT NOT NULL,
			payload      TEXT NOT NULL
		);
		CREATE INDEX IF NOT EXISTS idx_logs_exec ON execution_logs(execution_id, id);
	`)
	if err != nil {
		return fmt.Errorf("store: init schema: %w", err)
	}
	// Forward-compat: add columns introduced after the table first shipped, for
	// databases created by an earlier normalized schema.
	if err := s.ensureColumn("executions", "instruction", "TEXT NOT NULL DEFAULT ''"); err != nil {
		return err
	}
	return nil
}

// ensureColumn adds the column to table if it is not already present. Idempotent
// and safe to call on every startup.
func (s *SQLite) ensureColumn(table, column, decl string) error {
	rows, err := s.db.Query(`SELECT name FROM pragma_table_info(?)`, table)
	if err != nil {
		return err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return err
		}
		if name == column {
			return nil // already present
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	_, err = s.db.Exec(`ALTER TABLE ` + table + ` ADD COLUMN ` + column + ` ` + decl)
	return err
}

// hasLegacySchema reports whether an `executions` table exists with the old
// single-column JSON blob shape (a `data` column and no `repo_url` column).
func (s *SQLite) hasLegacySchema() (bool, error) {
	rows, err := s.db.Query(`SELECT name FROM pragma_table_info('executions')`)
	if err != nil {
		return false, err
	}
	defer func() { _ = rows.Close() }()
	var hasData, hasRepoURL bool
	for rows.Next() {
		var col string
		if err := rows.Scan(&col); err != nil {
			return false, err
		}
		switch col {
		case "data":
			hasData = true
		case "repo_url":
			hasRepoURL = true
		}
	}
	return hasData && !hasRepoURL, rows.Err()
}

// migrateLegacyExecutions copies rows from the old blob schema into the new
// normalized table. execution_logs is schema-compatible and left untouched.
func (s *SQLite) migrateLegacyExecutions() error {
	rows, err := s.db.Query(`SELECT data FROM executions`)
	if err != nil {
		return err
	}
	var migrated []model.Execution
	for rows.Next() {
		var data string
		if err := rows.Scan(&data); err != nil {
			_ = rows.Close()
			return err
		}
		var e model.Execution
		if err := json.Unmarshal([]byte(data), &e); err != nil {
			continue // skip unparseable legacy rows rather than abort the boot
		}
		migrated = append(migrated, e)
	}
	_ = rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}

	if _, err := s.db.Exec(`ALTER TABLE executions RENAME TO executions_legacy`); err != nil {
		return err
	}
	if _, err := s.db.Exec(`
		CREATE TABLE executions (
			id             TEXT PRIMARY KEY,
			ticket_id      TEXT NOT NULL DEFAULT '',
			repo_url       TEXT NOT NULL DEFAULT '',
			origin_branch  TEXT NOT NULL DEFAULT '',
			feature_branch TEXT NOT NULL DEFAULT '',
			instruction    TEXT NOT NULL DEFAULT '',
			prompt         TEXT NOT NULL DEFAULT '{}',
			status         TEXT NOT NULL,
			pr_url         TEXT NOT NULL DEFAULT '',
			created_at     DATETIME NOT NULL,
			updated_at     DATETIME NOT NULL
		)`); err != nil {
		return err
	}
	for i := range migrated {
		if err := s.SaveExecution(context.Background(), &migrated[i]); err != nil {
			return err
		}
	}
	_, err = s.db.Exec(`DROP TABLE executions_legacy`)
	return err
}

func (s *SQLite) SaveExecution(ctx context.Context, e *model.Execution) error {
	prompt, err := json.Marshal(e.Prompt)
	if err != nil {
		return fmt.Errorf("store: marshal prompt for %s: %w", e.ID, err)
	}
	_, err = s.db.ExecContext(ctx, `
		INSERT INTO executions
			(id, ticket_id, repo_url, origin_branch, feature_branch, instruction, prompt, status, pr_url, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET
			ticket_id=excluded.ticket_id, repo_url=excluded.repo_url,
			origin_branch=excluded.origin_branch, feature_branch=excluded.feature_branch,
			instruction=excluded.instruction, prompt=excluded.prompt,
			status=excluded.status, pr_url=excluded.pr_url,
			updated_at=excluded.updated_at`,
		e.ID, e.TicketID, e.RepoURL, e.OriginBranch, e.FeatureBranch, e.Instruction, string(prompt),
		e.Status, e.PRURL, e.CreatedAt, e.UpdatedAt,
	)
	if err != nil {
		return fmt.Errorf("store: save execution %s: %w", e.ID, err)
	}
	return nil
}

const execColumns = `id, ticket_id, repo_url, origin_branch, feature_branch, instruction, prompt, status, pr_url, created_at, updated_at`

func scanExecution(sc interface{ Scan(...any) error }) (*model.Execution, error) {
	var e model.Execution
	var prompt string
	if err := sc.Scan(&e.ID, &e.TicketID, &e.RepoURL, &e.OriginBranch, &e.FeatureBranch,
		&e.Instruction, &prompt, &e.Status, &e.PRURL, &e.CreatedAt, &e.UpdatedAt); err != nil {
		return nil, err
	}
	if prompt != "" {
		_ = json.Unmarshal([]byte(prompt), &e.Prompt)
	}
	return &e, nil
}

func (s *SQLite) GetExecution(ctx context.Context, id string) (*model.Execution, bool, error) {
	row := s.db.QueryRowContext(ctx, `SELECT `+execColumns+` FROM executions WHERE id = ?`, id)
	e, err := scanExecution(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, fmt.Errorf("store: get execution %s: %w", id, err)
	}
	return e, true, nil
}

func (s *SQLite) ListByTicket(ctx context.Context, ticketID string) ([]*model.Execution, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT `+execColumns+` FROM executions WHERE ticket_id = ? ORDER BY created_at`, ticketID)
	if err != nil {
		return nil, fmt.Errorf("store: list by ticket %s: %w", ticketID, err)
	}
	defer func() { _ = rows.Close() }()
	var out []*model.Execution
	for rows.Next() {
		e, err := scanExecution(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

func (s *SQLite) ListAll(ctx context.Context, limit int) ([]*model.Execution, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT `+execColumns+` FROM executions ORDER BY created_at DESC LIMIT ?`, limit)
	if err != nil {
		return nil, fmt.Errorf("store: list all: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var out []*model.Execution
	for rows.Next() {
		e, err := scanExecution(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

func (s *SQLite) UpdateStatus(ctx context.Context, id, status string) error {
	_, err := s.db.ExecContext(ctx,
		`UPDATE executions SET status = ?, updated_at = ? WHERE id = ?`, status, time.Now(), id)
	if err != nil {
		return fmt.Errorf("store: update status %s: %w", id, err)
	}
	return nil
}

func (s *SQLite) SetPRURL(ctx context.Context, id, prURL string) error {
	_, err := s.db.ExecContext(ctx,
		`UPDATE executions SET pr_url = ?, updated_at = ? WHERE id = ?`, prURL, time.Now(), id)
	if err != nil {
		return fmt.Errorf("store: set pr_url %s: %w", id, err)
	}
	return nil
}

func (s *SQLite) AppendLog(ctx context.Context, id string, ev model.LogEvent) error {
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO execution_logs (execution_id, type, payload) VALUES (?, ?, ?)`,
		id, ev.Type, ev.Payload)
	if err != nil {
		return fmt.Errorf("store: append log %s: %w", id, err)
	}
	return nil
}

func (s *SQLite) LogHistory(ctx context.Context, id string) ([]model.LogEvent, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT type, payload FROM execution_logs WHERE execution_id = ? ORDER BY id`, id)
	if err != nil {
		return nil, fmt.Errorf("store: log history %s: %w", id, err)
	}
	defer func() { _ = rows.Close() }()
	var out []model.LogEvent
	for rows.Next() {
		var ev model.LogEvent
		if err := rows.Scan(&ev.Type, &ev.Payload); err != nil {
			return nil, err
		}
		out = append(out, ev)
	}
	return out, rows.Err()
}

func (s *SQLite) ReconcileInterrupted(ctx context.Context) ([]string, error) {
	// Build the IN(...) placeholder list for the non-terminal states.
	args := make([]any, len(nonTerminal))
	ph := ""
	for i, st := range nonTerminal {
		if i > 0 {
			ph += ", "
		}
		ph += "?"
		args[i] = st
	}

	rows, err := s.db.QueryContext(ctx,
		`SELECT id FROM executions WHERE status IN (`+ph+`)`, args...)
	if err != nil {
		return nil, fmt.Errorf("store: find interrupted: %w", err)
	}
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			_ = rows.Close()
			return nil, err
		}
		ids = append(ids, id)
	}
	_ = rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}

	const note = "error: execution interrupted by runner restart"
	for _, id := range ids {
		if err := s.UpdateStatus(ctx, id, model.StatusFailed); err != nil {
			return nil, err
		}
		if err := s.AppendLog(ctx, id, model.LogEvent{Type: "log", Payload: note}); err != nil {
			return nil, err
		}
		if err := s.AppendLog(ctx, id, model.LogEvent{Type: "status", Payload: model.StatusFailed}); err != nil {
			return nil, err
		}
	}
	return ids, nil
}
