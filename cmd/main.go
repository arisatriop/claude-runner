package main

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/arisatriop/claude-runner/internal/broker"
	"github.com/arisatriop/claude-runner/internal/config"
	"github.com/arisatriop/claude-runner/internal/core"
	"github.com/arisatriop/claude-runner/internal/executor"
	"github.com/arisatriop/claude-runner/internal/handler"
	"github.com/arisatriop/claude-runner/internal/jira"
	"github.com/arisatriop/claude-runner/internal/store"
	"github.com/arisatriop/claude-runner/internal/ui"
)

func main() {
	logger := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelInfo}))
	slog.SetDefault(logger)

	cfg := config.Load(".env")
	if err := cfg.Validate(); err != nil {
		slog.Error("invalid configuration", "err", err)
		os.Exit(1)
	}

	repo, err := store.Open(cfg.DBPath)
	if err != nil {
		slog.Error("open store", "err", err)
		os.Exit(1)
	}
	defer func() { _ = repo.Close() }()

	svc := core.New(repo, broker.New())
	if err := svc.ReconcileInterrupted(context.Background()); err != nil {
		slog.Error("reconcile interrupted executions", "err", err)
		os.Exit(1)
	}

	ex := executor.New(cfg, svc)

	// Optional Jira integration: wired when credentials are configured.
	var tickets handler.TicketProvider
	var lister handler.TicketLister
	var searcher handler.TicketSearcher
	var detailer handler.TicketDetailer
	var meta handler.JiraMetadata
	if cfg.JiraBaseURL != "" && cfg.JiraAPIToken != "" {
		jiraClient := jira.New(cfg)
		tickets = jiraClient
		lister = jiraClient
		searcher = jiraClient
		detailer = jiraClient
		meta = jiraClient
	}

	// runCtx is cancelled on shutdown to stop in-flight runs (kills claude/git).
	runCtx, cancelRuns := context.WithCancel(context.Background())
	defer cancelRuns()

	api := handler.NewServer(runCtx, svc, ex, tickets, lister, searcher, detailer, meta, cfg.JiraReadyStatus, cfg.MaxConcurrent)

	if !cfg.AuthEnabled() {
		slog.Warn("API_TOKEN is not set — the API is UNAUTHENTICATED. " +
			"Anyone who can reach this port can execute code on this host. " +
			"Do not expose it to an untrusted network. See the README security model.")
	}

	// Root mux: /api/ is the authenticated API; / serves the board UI (no auth).
	rootMux := http.NewServeMux()
	rootMux.Handle("/api/", api.Routes(cfg.APIToken))
	rootMux.Handle("/", ui.Handler())

	srv := &http.Server{Addr: ":" + cfg.Port, Handler: rootMux}

	// Run the server until a shutdown signal arrives.
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	go func() {
		slog.Info("claude-runner listening", "port", cfg.Port)
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			slog.Error("server error", "err", err)
			os.Exit(1)
		}
	}()

	<-ctx.Done()
	slog.Info("shutdown signal received; draining")

	// 1) Stop accepting new connections.
	shutCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := srv.Shutdown(shutCtx); err != nil {
		slog.Error("http shutdown", "err", err)
	}

	// 2) Cancel in-flight runs (kills claude/git) and wait for them to unwind so
	// their status is persisted as failed rather than left dangling.
	cancelRuns()
	if api.WaitForRuns(15 * time.Second) {
		slog.Info("all runs drained; bye")
	} else {
		slog.Warn("timed out waiting for runs to drain; exiting anyway")
	}
}
