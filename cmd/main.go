package main

import (
	"bufio"
	"log"
	"net/http"
	"os"
	"strings"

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

	mux := http.NewServeMux()
	mux.Handle("POST /api/v1/executions", handler.NewExecuteHandler(s, ex, 3))
	mux.Handle("GET /api/v1/executions", handler.NewListHandler(s))
	mux.Handle("GET /api/v1/executions/{id}", handler.NewGetHandler(s))
	mux.Handle("GET /api/v1/executions/{id}/logs", handler.NewStreamHandler(s))

	apiToken := os.Getenv("API_TOKEN")
	if apiToken == "" {
		log.Printf("WARNING: API_TOKEN is not set — the API is UNAUTHENTICATED. " +
			"Anyone who can reach this port can execute code on this host. " +
			"Do not expose it to an untrusted network. See the README security model.")
	}
	srv := handler.RequireBearerToken(apiToken, mux)

	port := os.Getenv("PORT")
	if port == "" {
		port = "8081"
	}

	log.Printf("claude-runner listening on :%s", port)
	if err := http.ListenAndServe(":"+port, srv); err != nil {
		log.Fatal(err)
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
