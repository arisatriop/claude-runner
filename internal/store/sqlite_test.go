package store

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"
	"time"

	"github.com/arisatriop/claude-runner/internal/model"
)

func newRepo(t *testing.T) *SQLite {
	t.Helper()
	repo, err := Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { repo.Close() })
	return repo
}

func TestSQLite_SaveGetList(t *testing.T) {
	ctx := context.Background()
	repo := newRepo(t)
	e := &model.Execution{
		ID: "id-1", TicketID: "T-1", RepoURL: "https://github.com/o/r",
		OriginBranch: "main", FeatureBranch: "feat/x",
		Prompt:    model.Prompt{Whats: []string{"do a thing"}},
		Status:    model.StatusPending,
		CreatedAt: time.Now(), UpdatedAt: time.Now(),
	}
	if err := repo.SaveExecution(ctx, e); err != nil {
		t.Fatal(err)
	}

	got, ok, err := repo.GetExecution(ctx, "id-1")
	if err != nil || !ok {
		t.Fatalf("GetExecution ok=%v err=%v", ok, err)
	}
	if got.TicketID != "T-1" || got.RepoURL != "https://github.com/o/r" {
		t.Errorf("got %+v", got)
	}
	if len(got.Prompt.Whats) != 1 || got.Prompt.Whats[0] != "do a thing" {
		t.Errorf("prompt not round-tripped: %+v", got.Prompt)
	}

	if _, ok, _ := repo.GetExecution(ctx, "missing"); ok {
		t.Error("GetExecution returned ok=true for unknown id")
	}

	list, err := repo.ListByTicket(ctx, "T-1")
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 1 || list[0].ID != "id-1" {
		t.Errorf("ListByTicket = %+v", list)
	}
}

func TestSQLite_UpdateStatusAndPRURL(t *testing.T) {
	ctx := context.Background()
	repo := newRepo(t)
	repo.SaveExecution(ctx, &model.Execution{ID: "id-2", Status: model.StatusPending, CreatedAt: time.Now(), UpdatedAt: time.Now()})

	if err := repo.UpdateStatus(ctx, "id-2", model.StatusRunning); err != nil {
		t.Fatal(err)
	}
	if err := repo.SetPRURL(ctx, "id-2", "https://github.com/o/r/pull/1"); err != nil {
		t.Fatal(err)
	}
	got, _, _ := repo.GetExecution(ctx, "id-2")
	if got.Status != model.StatusRunning {
		t.Errorf("status = %q, want running", got.Status)
	}
	if got.PRURL != "https://github.com/o/r/pull/1" {
		t.Errorf("prURL = %q", got.PRURL)
	}
}

func TestSQLite_LogsPersistAcrossReopen(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "test.db")

	r1, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	r1.SaveExecution(ctx, &model.Execution{ID: "id-3", Status: model.StatusRunning, CreatedAt: time.Now(), UpdatedAt: time.Now()})
	r1.AppendLog(ctx, "id-3", model.LogEvent{Type: "log", Payload: "line one"})
	r1.AppendLog(ctx, "id-3", model.LogEvent{Type: "status", Payload: model.StatusDone})
	r1.Close()

	r2, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer r2.Close()
	hist, err := r2.LogHistory(ctx, "id-3")
	if err != nil {
		t.Fatal(err)
	}
	if len(hist) != 2 || hist[0].Payload != "line one" || hist[1].Type != "status" {
		t.Errorf("history not persisted in order: %+v", hist)
	}
}

func TestSQLite_ReconcileInterrupted(t *testing.T) {
	ctx := context.Background()
	repo := newRepo(t)
	repo.SaveExecution(ctx, &model.Execution{ID: "run", Status: model.StatusRunning, CreatedAt: time.Now(), UpdatedAt: time.Now()})
	repo.SaveExecution(ctx, &model.Execution{ID: "done", Status: model.StatusDone, CreatedAt: time.Now(), UpdatedAt: time.Now()})

	ids, err := repo.ReconcileInterrupted(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(ids) != 1 || ids[0] != "run" {
		t.Fatalf("reconciled = %v, want [run]", ids)
	}

	got, _, _ := repo.GetExecution(ctx, "run")
	if got.Status != model.StatusFailed {
		t.Errorf("interrupted run status = %q, want failed", got.Status)
	}
	done, _, _ := repo.GetExecution(ctx, "done")
	if done.Status != model.StatusDone {
		t.Errorf("terminal run status = %q, must not be reconciled", done.Status)
	}
	// Reconciliation should have appended a note + status event.
	hist, _ := repo.LogHistory(ctx, "run")
	if len(hist) < 2 {
		t.Errorf("expected reconciliation to log note+status, got %+v", hist)
	}
}

// TestSQLite_MigratesLegacyBlobSchema verifies a pre-Phase-3 database (single
// JSON `data` column) is migrated into the normalized schema on Open, preserving
// the row and its logs.
func TestSQLite_MigratesLegacyBlobSchema(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "legacy.db")

	// Hand-build the old schema and seed a row + a log, as the old code wrote it.
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`
		CREATE TABLE executions (id TEXT PRIMARY KEY, data TEXT NOT NULL, created_at DATETIME NOT NULL);
		CREATE TABLE execution_logs (id INTEGER PRIMARY KEY AUTOINCREMENT, execution_id TEXT NOT NULL, type TEXT NOT NULL, payload TEXT NOT NULL);
	`); err != nil {
		t.Fatal(err)
	}
	const data = `{"id":"old-1","ticketId":"T-old","repoUrl":"https://github.com/o/r","status":"done","prUrl":"https://github.com/o/r/pull/9"}`
	if _, err := db.Exec(`INSERT INTO executions (id, data, created_at) VALUES (?, ?, ?)`, "old-1", data, time.Now()); err != nil {
		t.Fatal(err)
	}
	db.Exec(`INSERT INTO execution_logs (execution_id, type, payload) VALUES (?, ?, ?)`, "old-1", "log", "legacy line")
	db.Close()

	repo, err := Open(path) // triggers migration
	if err != nil {
		t.Fatalf("Open with legacy schema: %v", err)
	}
	defer repo.Close()

	got, ok, err := repo.GetExecution(ctx, "old-1")
	if err != nil || !ok {
		t.Fatalf("migrated row missing: ok=%v err=%v", ok, err)
	}
	if got.TicketID != "T-old" || got.Status != model.StatusDone || got.PRURL != "https://github.com/o/r/pull/9" {
		t.Errorf("migrated row wrong: %+v", got)
	}
	hist, _ := repo.LogHistory(ctx, "old-1")
	if len(hist) != 1 || hist[0].Payload != "legacy line" {
		t.Errorf("legacy logs not preserved: %+v", hist)
	}
}
