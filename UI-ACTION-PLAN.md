# UI Action Plan — Claude Runner Board Monitor

## Goal

Add a web-based board UI to claude-runner so users can monitor and control
executions from a browser, without touching the CLI or curl. The UI runs
alongside the existing runner (same binary, same port) — no extra services.

---

## Architecture Decisions

| Decision | Choice | Rationale |
|---|---|---|
| Deployment | Embedded in binary | Zero extra infra; same port, same process |
| Frontend | Vanilla HTML/JS (single file) | No build toolchain; easy to contribute to |
| Control | Full (create + cancel + monitor) | More useful than read-only view |
| Auth | UI HTML public, API gated by bearer token | Token stored in browser localStorage |

---

## What Changes

### Backend (minimal)

1. **`internal/store/store.go`** — add `ListAll(ctx, limit int)` to `Repository` interface.
2. **`internal/store/sqlite.go`** — implement `ListAll`: `SELECT … ORDER BY created_at DESC LIMIT ?`.
3. **`internal/core/service.go`** — add `GetAll(ctx) ([]*model.Execution, error)` that delegates to `ListAll`.
4. **`internal/handler/handler.go`** — add `GetAll` to the `Service` interface.
5. **`internal/handler/server.go`** — update `handleList`: when `ticketId` query param is absent, return all executions (call `GetAll`); when present, filter by ticket (existing behavior).
6. **`cmd/main.go`** — replace the single-handler `http.Server` with a root mux:
   - `/api/` → existing `api.Routes()` (auth middleware applies)
   - `/` → `ui.Handler()` (no auth, serves static HTML)

### New Package

**`internal/ui/ui.go`** + **`internal/ui/index.html`**

- `ui.go` embeds `index.html` via `//go:embed` and exposes `Handler() http.Handler`.
- `index.html` is the complete self-contained board UI (no external CDN dependencies).

---

## UI Feature List

### Board view (main screen)

- Six status columns side-by-side: **Pending → Queued → Cloning → Running → Done → Failed**
- Each column shows a count badge and a scrollable list of execution cards
- Cards display: truncated ID, repo (domain/org/repo), branch (`origin → feature`), time-ago, PR link if done
- Board auto-refreshes every 5 seconds

### Detail panel (right side)

Opens when a card is clicked:
- Execution metadata: ID, status badge, repo URL, branches, created time, PR URL, ticket ID
- **Cancel** button (visible only when status is pending/queued/cloning/running)
- Live log stream using `fetch()` + `ReadableStream` (bearer token in header — avoids `EventSource` limitation with custom headers)
- Auto-scroll to bottom; pauses when user scrolls up

### New Execution modal

Triggered by "+ New Execution" button in the header:
- Fields: `repoUrl` (required), `originBranch` (required), `featureBranch` (required), `instruction` (optional), `ticketId` (optional)
- On submit: `POST /api/v1/executions` → closes modal, opens detail panel for the new run

### Header

- Title + live-indicator dot (pulsing when board refreshes)
- Stats: Total / Running / Done / Failed
- Bearer token input (password field) — saved to `localStorage`, sent with every API call

---

## File Changeset Summary

```
internal/store/store.go        — add ListAll to interface
internal/store/sqlite.go       — implement ListAll
internal/core/service.go       — add GetAll
internal/handler/handler.go    — add GetAll to Service interface
internal/handler/server.go     — make ticketId optional in handleList
internal/ui/ui.go              — NEW: embed + Handler()
internal/ui/index.html         — NEW: full board UI
cmd/main.go                    — root mux; register /api/ and /
```

---

## Non-Goals (out of scope for this plan)

- No separate UI process / Docker service
- No npm / build step / node_modules
- No pagination (limit 200 rows is sufficient for now)
- No user management or role-based access
- No dark/light theme toggle (dark terminal theme only)
