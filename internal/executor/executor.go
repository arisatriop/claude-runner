// Package executor runs a single execution end to end: clone/checkout the repo,
// inject run secrets, spawn the claude CLI, and stream its output. The work is
// split across files by concern — git.go (repo ops), claude.go (process spawn),
// stream.go (stream-json parsing + process-group reaping), prompt.go (template
// rendering) — while this file holds the type and the Run orchestration.
package executor

import (
	"context"
	"path/filepath"
	"sync"

	"github.com/arisatriop/claude-runner/internal/config"
	"github.com/arisatriop/claude-runner/internal/forge"
	"github.com/arisatriop/claude-runner/internal/model"
)

// EventSink receives status changes and log output from a run. *core.Service
// satisfies it; the narrow interface keeps the executor decoupled from the
// persistence/broker stack and trivially mockable in tests.
type EventSink interface {
	UpdateStatus(id, status string)
	SetPRURL(id, prURL string)
	Publish(id string, ev model.LogEvent)
}

type Executor struct {
	cfg   *config.Config
	store EventSink

	mu        sync.Mutex
	repoLocks map[string]*repoLock
}

// repoLock is a per-repo mutex with a reference count so the map entry can be
// pruned once no execution holds or is waiting on it (avoids unbounded growth).
type repoLock struct {
	mu   sync.Mutex
	refs int
}

func New(cfg *config.Config, s EventSink) *Executor {
	return &Executor{cfg: cfg, store: s, repoLocks: make(map[string]*repoLock)}
}

// lockRepo blocks until this execution holds the exclusive lock for repoPath,
// then returns the release function. Executions that share a repo working
// directory are serialized so they can never corrupt each other's checkout;
// executions on different repos run in parallel. The lock is reference-counted
// and removed from the map when the last waiter releases it.
func (e *Executor) lockRepo(repoPath string) func() {
	e.mu.Lock()
	rl, ok := e.repoLocks[repoPath]
	if !ok {
		rl = &repoLock{}
		e.repoLocks[repoPath] = rl
	}
	rl.refs++
	e.mu.Unlock()

	rl.mu.Lock()
	return func() {
		rl.mu.Unlock()
		e.mu.Lock()
		rl.refs--
		if rl.refs == 0 {
			delete(e.repoLocks, repoPath)
		}
		e.mu.Unlock()
	}
}

func (e *Executor) Run(ctx context.Context, exec *model.Execution) {
	repoName := repoName(exec.RepoURL)
	repoPath := filepath.Join(e.cfg.WorkspacesDir, repoName)

	// Select the hosting provider once for this run (nil for a generic remote).
	f := forge.For(exec.RepoURL)

	// Serialize executions that share this repo's working directory. A run for
	// another repo proceeds in parallel; a second run for the same repo waits
	// here until the first releases the lock.
	unlock := e.lockRepo(repoPath)
	defer unlock()

	// A shutdown may have fired while we waited for the repo lock.
	if err := ctx.Err(); err != nil {
		e.fail(exec.ID, err)
		return
	}

	e.store.UpdateStatus(exec.ID, model.StatusCloning)
	if err := e.cloneOrPull(ctx, f, exec.RepoURL, repoPath, exec.OriginBranch, exec.ID); err != nil {
		e.fail(exec.ID, err)
		return
	}

	if err := e.checkoutOriginBranch(ctx, repoPath, exec.OriginBranch, exec.ID); err != nil {
		e.fail(exec.ID, err)
		return
	}

	if err := e.writeRepoEnv(repoPath); err != nil {
		e.fail(exec.ID, err)
		return
	}

	// The PR/MR workflow instructions are provider-specific and supplied by the
	// selected forge, so the prompt template stays provider-neutral.
	prWorkflow := genericPRWorkflow
	if f != nil {
		prWorkflow = f.PRWorkflow()
	}

	e.store.UpdateStatus(exec.ID, model.StatusRunning)
	if err := e.runClaude(ctx, f, repoPath, exec.ID, buildPrompt(exec, repoPath, prWorkflow)); err != nil {
		e.fail(exec.ID, err)
		return
	}

	e.store.UpdateStatus(exec.ID, model.StatusDone)
}

func (e *Executor) fail(execID string, err error) {
	e.store.Publish(execID, model.LogEvent{Type: "log", Payload: "error: " + err.Error()})
	e.store.UpdateStatus(execID, model.StatusFailed)
}
