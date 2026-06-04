package main

import (
	"bufio"
	"context"
	"errors"
	"log"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/arisatriop/claude-runner/internal/executor"
	"github.com/arisatriop/claude-runner/internal/handler"
	"github.com/arisatriop/claude-runner/internal/store"
)

func main() {
	loadEnv(".env")

	dbPath := os.Getenv("DB_PATH")
	if dbPath == "" {
		dbPath = "claude-runner.db"
	}

	s := store.New(dbPath)
	ex := executor.New(s)

	// runCtx is cancelled on shutdown to stop in-flight runs (kills claude/git).
	runCtx, cancelRuns := context.WithCancel(context.Background())
	defer cancelRuns()

	execHandler := handler.NewExecuteHandler(runCtx, s, ex, 3)

	mux := http.NewServeMux()
	mux.Handle("POST /api/v1/executions", execHandler)
	mux.Handle("GET /api/v1/executions", handler.NewListHandler(s))
	mux.Handle("GET /api/v1/executions/{id}", handler.NewGetHandler(s))
	mux.Handle("GET /api/v1/executions/{id}/logs", handler.NewStreamHandler(s))

	apiToken := os.Getenv("API_TOKEN")
	if apiToken == "" {
		log.Printf("WARNING: API_TOKEN is not set — the API is UNAUTHENTICATED. " +
			"Anyone who can reach this port can execute code on this host. " +
			"Do not expose it to an untrusted network. See the README security model.")
	}

	port := os.Getenv("PORT")
	if port == "" {
		port = "8081"
	}
	srv := &http.Server{Addr: ":" + port, Handler: handler.RequireBearerToken(apiToken, mux)}

	// Run the server until a shutdown signal arrives.
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	go func() {
		log.Printf("claude-runner listening on :%s", port)
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Fatalf("server error: %v", err)
		}
	}()

	<-ctx.Done()
	log.Printf("shutdown signal received; draining...")

	// 1) Stop accepting new connections.
	shutCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := srv.Shutdown(shutCtx); err != nil {
		log.Printf("http shutdown: %v", err)
	}

	// 2) Cancel in-flight runs (kills claude/git) and wait for them to unwind so
	// their status is persisted as failed rather than left dangling.
	cancelRuns()
	if execHandler.WaitForRuns(15 * time.Second) {
		log.Printf("all runs drained; bye")
	} else {
		log.Printf("timed out waiting for runs to drain; exiting anyway")
	}
}

func loadEnv(path string) {
	f, err := os.Open(path)
	if err != nil {
		return
	}
	defer f.Close()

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
			os.Setenv(k, v)
		}
	}
}
