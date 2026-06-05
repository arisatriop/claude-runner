# Claude Runner

> An asynchronous AI software engineer you self-host. Describe a piece of work
> over an HTTP API; Claude Runner clones the repo, implements it, commits,
> pushes, and **opens a pull request** — autonomously. Your job shrinks to
> **reviewing the result**.

Claude Runner wraps the [`claude`](https://claude.com/claude-code) CLI in a small
Go service that turns a single API request into an end-to-end, hands-off coding
run with **realtime logs** streamed back over Server-Sent Events.

---

## ⚠️ Security model — read this first

Claude Runner executes `claude --dangerously-skip-permissions` against the repo
you give it. **That is arbitrary code execution on the host, by design** — the
whole point is an unattended agent that can run builds, tests, and git.

- **Set `API_TOKEN`.** Every request must then send `Authorization: Bearer
  <token>`. If `API_TOKEN` is left empty the API is **unauthenticated** and the
  server logs a loud warning at startup — anyone who can reach the port can
  trigger a run. Only acceptable on a fully trusted, local-only network.
- Treat the host as compromisable by whatever the agent runs. **Run it inside a
  disposable container or VM**, not on your daily-driver machine — see
  [Running in a container](#running-in-a-container).
- Secrets (`GITHUB_TOKEN`, Jira credentials) are passed to the run. They are kept
  out of the repo's git config and out of `git add -A` (via the credential helper
  and `.git/info/exclude`), but you should still scope them to the minimum needed
  and rotate them if leaked.

The safe deployment is: **`API_TOKEN` set, local-only / trusted networking,
inside an isolated environment.**

---

## How it works

```
  POST /api/v1/executions                 ┌─────────────────────────────┐
  { repo, branch, instructions }  ───────▶│         Claude Runner         │
                                          │                               │
  GET  .../{id}/logs   (SSE)   ◀──────────│  clone ▸ run claude ▸ commit  │
                                          │      ▸ push ▸ open PR         │
                                          └──────────────┬────────────────┘
                                                         ▼
                                              Pull Request opened ▸ you review
```

A run moves through these statuses:
`pending → queued → cloning → running → done | failed`.

Runs against the **same repo** are serialized (so checkouts can't corrupt each
other); runs against **different repos** proceed in parallel, up to a concurrency
limit.

---

## Prerequisites

- **Go 1.25+** (to build)
- **[`claude` CLI](https://claude.com/claude-code)** on `PATH`, authenticated
- **`git`** and **`gh`** (GitHub CLI) on `PATH`
- A **GitHub token** with permission to push and open PRs on your target repos

## Quickstart

```bash
# 1. Configure
cp .env.example .env
# edit .env — set GITHUB_TOKEN, JIRA_* (optional), WORKSPACES_DIR, etc.

# 2. Run
go run ./cmd            # or: make run

# 3. Dispatch a job (send the bearer token if API_TOKEN is set)
curl -sS -X POST http://localhost:8081/api/v1/executions \
  -H "Authorization: Bearer $API_TOKEN" \
  -H 'Content-Type: application/json' \
  -d '{
    "repoUrl": "https://github.com/you/your-repo.git",
    "originBranch": "main",
    "featureBranch": "feat/add-widget",
    "instruction": "Add a /healthz endpoint that returns 200 OK"
  }'

# ...or use the structured prompt instead of (or alongside) instruction,
# and attach an optional ticketId for the Jira workflow:
#   {
#     "ticketId": "PROJ-123",
#     "repoUrl": "...", "originBranch": "main", "featureBranch": "feat/PROJ-123",
#     "prompt": {
#       "whats": ["Add a /healthz endpoint that returns 200 OK"],
#       "hows": ["Reuse the existing router in internal/api"],
#       "acceptances": ["GET /healthz returns 200 with body \"ok\""]
#     }
#   }

# 4. Follow the logs in realtime (SSE)
curl -N -H "Authorization: Bearer $API_TOKEN" \
  http://localhost:8081/api/v1/executions/<id>/logs
```

When the run finishes, the PR URL is captured automatically and exposed on the
execution record (`prUrl`).

---

## API

Base path: `/api/v1`. When `API_TOKEN` is set, every request must carry
`Authorization: Bearer <token>` or it gets `401 Unauthorized`.

| Method | Path | Description |
|--------|------|-------------|
| `POST` | `/executions` | Dispatch a new run. Returns `201 Created` with the execution and a `Location` header pointing at it. |
| `GET`  | `/executions?ticketId=<id>` | List executions for a ticket. |
| `GET`  | `/executions/{id}` | Fetch a single execution. |
| `GET`  | `/executions/{id}/logs` | Stream logs (Server-Sent Events). |
| `POST` | `/executions/{id}/cancel` | Stop an in-flight run (`202`). `409` if it is not running; `404` if unknown. |

### Request body (`POST /executions`)

| Field | Type | Required | Notes |
|-------|------|----------|-------|
| `repoUrl` | string | ✓ | Repo to clone (HTTPS or SSH). The provider is picked from the host: GitHub (`GITHUB_TOKEN`) or GitLab (`GITLAB_TOKEN`). |
| `originBranch` | string | ✓ | Base branch the work starts from. |
| `featureBranch` | string | ✓ | Branch the PR is opened from. Must not be `main`/`master`. |
| `instruction` | string | ✓† | Free-form description of the work. |
| `prompt.whats` | string[] | ✓† | What to build. |
| `prompt.hows` | string[] | – | How to approach it. |
| `prompt.acceptances` | string[] | – | Acceptance criteria. |
| `ticketId` | string | ✓† | Optional. When set, the run posts status to the Jira ticket; and if Jira is configured, a ticketId on its own can *supply* the instruction (fetched from the ticket's summary + description). When omitted, the ticket steps are skipped. |

† Provide **at least one** source of work: `instruction`, a structured `prompt`
(`whats`/`hows`/`acceptances`), or — when Jira is configured — a `ticketId` the
runner resolves into an instruction. You may combine them.

---

## Configuration

All configuration is via environment variables (loaded from `.env` if present).
See [`.env.example`](.env.example) for the full list.

| Variable | Default | Purpose |
|----------|---------|---------|
| `PORT` | `8081` | HTTP listen port. |
| `API_TOKEN` | – | Shared bearer token required on every request. Empty = unauthenticated (logs a warning). |
| `DB_PATH` | `claude-runner.db` | SQLite file for execution + log history. |
| `WORKSPACES_DIR` | `~/workspaces` | Where repos are cloned. |
| `GITHUB_TOKEN` | – | Auth for clone/push and opening PRs. |
| `JIRA_BASE_URL`, `JIRA_EMAIL`, `JIRA_API_TOKEN` | – | Optional Jira integration. |
| `DATABASE_URL_RO` | – | Optional read-only Postgres URL the *task* may query via `psql`. |
| `CLAUDE_MODEL` | – | Pin the model the `claude` CLI uses (e.g. `claude-sonnet-4-6`). |
| `CLAUDE_TIMEOUT` | `30m` | Max wall-clock per `claude` run (Go duration). |

---

## Running in a container

Because the agent runs with broad host access, the recommended deployment is an
**isolated, disposable container** — never your daily-driver machine.

```bash
docker build -t claude-runner .
docker run --rm -p 8081:8081 --env-file .env claude-runner
```

Or with Compose (persists the SQLite DB and cloned repos on named volumes):

```bash
docker compose up --build      # reads .env
docker compose down            # stop
```

The image bundles `git` and `gh`. It deliberately **does not** include the
`claude` CLI, because that carries your Anthropic credentials. Provision it
yourself — for example by extending the image to install and authenticate
`claude`, or by mounting an authenticated CLI/config into the container (see the
commented mount in `docker-compose.yml`) — and make sure `claude` is on `PATH`
inside the container. Keep the published port bound to a trusted network and set
`API_TOKEN`.

---

## Architecture

```
cmd/            entrypoint, dependency wiring
internal/
  handler/      HTTP handlers (dispatch, get, list, SSE log stream)
  executor/     git orchestration + claude process lifecycle + log streaming
  store/        SQLite persistence + in-memory pub/sub for live logs
  model/        domain types (Execution, Prompt, status constants)
  jira/         optional Jira client
```

A deeper design review and the planned target architecture live in
[`ARCHITECTURE-AUDIT.md`](ARCHITECTURE-AUDIT.md).

---

## Development

```bash
make test     # go test ./...
make vet      # go vet ./...
make fmt      # gofmt -w .
make run      # run the service locally
```

See [CONTRIBUTING.md](CONTRIBUTING.md) for how to propose changes.

---

## Roadmap

Claude Runner is early and evolving in the open. Near-term direction:

- ✅ **Security:** bearer-token auth, token kept out of the git remote/config,
  secrets excluded from `git add -A`, repo-URL/branch validation, sandbox docs.
- ✅ **Robustness:** graceful shutdown + run cancellation, startup reconciliation
  of interrupted runs, surfaced DB errors, bounded live-log broker, data-race fix.
- ✅ **Forge abstraction:** provider picked from the repo URL; GitHub and GitLab
  each follow their own PR/MR workflow behind one seam (GitLab is implemented but
  not yet exercised against a live GitLab repo).
- ✅ **Flexible input:** free-form instruction and/or structured prompt; optional
  `ticketId` (populated from Jira when configured).
- ✅ **Architecture:** structured config + logging, repository interface, `/api/v1`.

Full detail and rationale: [`ARCHITECTURE-AUDIT.md`](ARCHITECTURE-AUDIT.md).

---

## License

[MIT](LICENSE) © Ari Satrio
