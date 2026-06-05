# Claude Runner — Architecture Audit & Redesign Proposal

> Status: **audit only — no code changed.** This document is the plan; execution
> is deferred and staged (see Roadmap). Breaking changes to API/schema/config are
> on the table, per the project owner's decision.
>
> Scope reviewed: all 15 tracked files (`cmd/`, `internal/{executor,handler,jira,model,store}`,
> `templates/runner-ship.md`, config & scripts). ~600 LOC of Go.

---

## 0. Product vision (agreed)

**Claude Runner is an asynchronous AI software engineer for individual,
self-hosting developers.** A developer describes a piece of work; the AI executes
it end-to-end and autonomously — clone, implement, commit, push — stopping at an
opened **PR (GitHub) / MR (GitLab)**. The human's role collapses to **reviewing
the result** at that final gate. There is no mid-run intervention by design.

Decisions that shape the architecture:

| Axis | Decision | Architectural consequence |
|------|----------|---------------------------|
| **Forge** | **GitHub now, GitLab later** | Implement GitHub only for v1, but build behind a `Forge` interface from day one so adding GitLab = one new implementation, not surgery. |
| **Input** | **Free-form *and* structured** (what/how/acceptance); ticket integration (Jira) is **one optional source**, not required | Decouple Jira from the core; accept instructions/`repoUrl` directly in the request; tickets become a pluggable input provider. |
| **Users** | **Individual developers, self-host** | Single shared bearer token is enough — no multi-tenant, no per-user auth, no quotas. Actively avoid platform/team complexity in v1. |

Because the loop is fully autonomous and human review happens only at the end,
**output quality and transparency *are* the product**: clean PR/MR (summary, test
plan), and traceable realtime logs. The existing SSE log stream already serves
this goal. Full autonomy also means full blast radius — which is exactly why auth
+ sandboxing stay 🔴 (see §3.1).

---

## 1. Executive summary

The codebase is **healthier than a first-time OSS author usually fears**. Package
layout is idiomatic, concurrency handling in the executor is genuinely careful
(deadlock avoidance, process-group reaping, per-repo serialization), and comments
explain *why* rather than *what*. This is not a project that needs a rewrite.

What it needs is **the scaffolding that makes a repo safe to open to the world**
(tests, CI, license, docs, security model) plus a handful of **targeted
structural and correctness fixes**. The end state is equivalent to a "revamp"
but reached incrementally, behind a test safety net, with no big-bang regression
risk.

**The single most important fact about this project:** it executes
`claude --dangerously-skip-permissions` against arbitrary repos supplied over an
**unauthenticated** HTTP API. That is *remote code execution as a feature*. The
security model must be explicit and front-and-center before this goes public.

Severity legend: 🔴 must-fix before public · 🟠 should-fix soon · 🟡 nice-to-have.

---

## 2. Current architecture (as-is)

```
cmd/main.go ──┐  hand-rolled .env loader, wires deps, ListenAndServe (no shutdown)
              │
              ├─ handler/ ── 4 separate structs (Execute/Get/List/Stream),
              │              each with its own constructor; no middleware,
              │              no auth, no request logging/recovery
              │
              ├─ executor/ ─ git orchestration + claude process mgmt +
              │              stream-json parsing + prompt templating
              │              (all in one ~400-line file)
              │
              ├─ store/ ──── in-memory cache  +  SQLite persistence  +
              │              pub/sub broker   (three responsibilities, one type)
              │
              ├─ model/ ──── Execution + Prompt structs (clean)
              │
              └─ jira/ ───── HTTP client — DEAD CODE (not wired into main)
```

### What's already good (keep it)
- Idiomatic `cmd` + `internal/...` layout.
- Executor concurrency: per-repo mutex, `maxConcurrent` semaphore, `claude`
  timeout, full process-group `SIGKILL` to reap orphans, deadlock-safe pipe
  draining. The comments here encode real, hard-won fixes — **do not lose them.**
- Secrets via env; `.env` and `*.db` git-ignored; repo `.env` written `0o600`.
- Uses Go 1.22+ method-based routing (`POST /api/executions`).
- SSE streaming with history replay on subscribe.

---

## 3. Findings

### 3.1 Security 🔴

| # | Finding | Where | Risk |
|---|---------|-------|------|
| S1 | **No API authentication.** Anyone who can reach the port can trigger arbitrary code execution on the host (via `--dangerously-skip-permissions`). | all handlers | Critical RCE |
| S2 | **Secrets written into the cloned repo's working tree** (`config/.env` with Jira + GitHub tokens + DB URL), then a Claude run operates in that tree and may `git add -A`. | `executor.go:386` `writeRepoEnv` | Token leak into a PR |
| S3 | **GitHub token embedded in the clone URL** (`https://x-access-token:$TOKEN@github.com/...`). Git errors stream to logs and may echo the URL. | `executor.go:171` `withGitHubAuth` + `streamCmd` | Token leak in logs |
| S4 | **`repoUrl` is unvalidated** — any host/path is cloned. Combined with S1, an attacker controls what gets cloned and executed. | `execute.go:34` | SSRF-ish / arbitrary fetch |
| S5 | No sandboxing guidance. The blast radius (host filesystem, network, the injected tokens) is unbounded. | design | Operational |

**Direction:** optional bearer-token auth middleware (warn loudly at startup when
unset); inject Git credentials via a credential helper / `GIT_ASKPASS` instead of
the URL; pass secrets to the Claude run via env or a path *outside* the repo tree;
validate/allow-list `repoUrl`; document a "run inside a disposable container/VM"
deployment as the recommended default.

### 3.2 Correctness & robustness 🟠

| # | Finding | Where |
|---|---------|-------|
| C1 | **No graceful shutdown.** `ListenAndServe` direct; SIGINT kills in-flight executions abruptly, leaving DB rows stuck in `running`. | `main.go:38` |
| C2 | **No `context.Context` in the execution path.** Executions can't be cancelled (no API to stop a run; shutdown can't drain). | `executor.Run` |
| C3 | **Stale state after restart.** Reload keeps `running`/`queued` rows as-is; orphaned executions appear "running" forever. No reconciliation. | `store.loadFromDB` |
| C4 | **DB write errors swallowed.** `persistExecution`/`persistLog` ignore the `Exec` error — silent data loss. | `store.go:197,209` |
| C5 | **Unbounded memory growth.** `Store` keeps *every* execution and *all* log history in memory forever, despite SQLite holding the same data. Long-running server leaks. | `store.go:22` |
| C6 | **Silent log-event drop** on a slow subscriber (`select { default: }`). Realtime viewers can miss lines with no signal. | `store.go:163` |
| C7 | **No-op + inconsistent path handling.** `get.go` does `strings.TrimPrefix(r.PathValue("id"), "")` (TrimPrefix with `""` is a no-op); `stream.go` re-implements path parsing (`extractID`) instead of using `r.PathValue("id")`. | `get.go:20`, `stream.go:65` |
| C8 | **`featureBranch` ∈ {main,master} not rejected at the API.** Only the prompt template guards it; a misconfigured caller relies on the LLM to refuse. | `execute.go:34` |
| C9 | **`repoLocks` map never pruned** — one mutex per repo path, retained forever. Minor unbounded growth. | `executor.go:43` |

### 3.3 Architecture & maintainability 🟡

| # | Finding | Direction |
|---|---------|-----------|
| A1 | **`Store` has three jobs** (cache + persistence + pub/sub). | Split into `Repository` (persistence, behind an interface) and `Broker`/`Hub` (pub/sub). |
| A2 | **No persistence interface.** Concrete `*store.Store` wired everywhere → can't mock → hard to test handlers. | Define `Repository` interface; handlers depend on it. |
| A3 | **Opaque JSON blob schema.** `executions.data` is a JSON column; you can't query by status/ticket in SQL, so `ticketIndex` is rebuilt in memory. | Normalize columns (`id, ticket_id, status, pr_url, created_at, updated_at, prompt JSON`); index `ticket_id`, `status`. Logs: index `(execution_id, id)`. |
| A4 | **Executor mixes 4 concerns** (git, claude process, stream parsing, templating) in one file. | Split: `gitops`, `claudecli`, `streamparse`, `prompt`. Keep the careful process-group logic intact. |
| A5 | **Scattered config.** `os.Getenv` is read ad hoc in executor, store, jira, main. | One `Config` struct, loaded + validated once at startup, passed via DI. Replace hand-rolled `loadEnv`. |
| A6 | **4 handler structs + constructors** for what is one API surface. | A single `Server`/`API` type holding deps + a `Routes()` method; add middleware chain (recovery, request-id, logging, auth, CORS). |
| A7 | **No structured logging.** stdlib `log`, no levels/fields. | Adopt `log/slog` (stdlib, Go 1.21+). |
| A8 | **`jira` package is dead code** (not wired into `main`). | ✅ Repositioned and **wired** as the optional ticket input provider: when Jira is configured, a request with only a `ticketId` has its instruction populated from the ticket (summary + description) via the `handler.TicketProvider` seam. `customfield_10100` is configurable via `JIRA_REPO_URL_FIELD`; the package is config-driven (no `os.Getenv`) and tested. |
| A9 | **`.scripts/run.sh` depends on `nodemon`** (a Node tool) for a Go project. | Use `air` (Go live-reload) or a `Makefile` target; drop the Node dependency. |

### 3.4 Open-source readiness 🔴 (blockers for "going public")

| # | Missing | Why it blocks |
|---|---------|---------------|
| O1 | **LICENSE** | Without it, the repo is legally *all rights reserved* — nobody may use or contribute. Pick MIT or Apache-2.0. |
| O2 | **README.md** | No front door: what it is, quickstart, API examples, architecture, **security model**. |
| O3 | **CI** (`.github/workflows`) | `gofmt -l`, `go vet`, `go build ./...`, `go test -race ./...`, and `golangci-lint` (v2, separate job) — all on every PR ✅. |
| O4 | **Tests** (currently 0) | Start with pure functions: `buildPrompt`, `withGitHubAuth`, `repoName`, `extractID`, plus a `Repository` round-trip. |
| O5 | **CONTRIBUTING.md + issue/PR templates** | Sets expectations; lowers the bar for first contributions. |
| O6 | Dockerfile + (compose) | Reproducible run + the recommended sandboxed deployment from §3.1. Dockerfile ✅ (Phase 1); `docker-compose.yml` ✅ (env_file + persistent volumes for DB/workspaces). |

---

## 4. Proposed target architecture (if breaking changes accepted)

```
cmd/claude-runner/main.go      flags+env → Config → wire → run w/ graceful shutdown

internal/
  config/      Config struct, Load() + Validate(); single source of truth
  api/         Server{deps}, Routes(), middleware/ (recovery, reqid, slog, auth, cors)
  core/        domain: Execution, Prompt, lifecycle/status, Service (orchestration)
  store/       Repository interface + sqlite impl (normalized schema, indexed)
  broker/      pub/sub Hub: Subscribe/Publish/replay, explicit backpressure policy
  runner/      executor split:
                 git.go        clone/fetch/checkout/reset (credential-helper auth)
                 claude.go     spawn claude, process-group lifecycle + timeout
                 stream.go     stream-json → log events
                 prompt.go     template render (buildPrompt)
  forge/       Forge interface: OpenOrReusePR(ctx, opts) (URL, error) + auth/clone helpers
                 github.go     v1 implementation (gh + REST fallback, token auth)
                 gitlab.go     deferred — added later w/o touching callers
  input/       instruction sources behind one interface:
                 request.go    free-form + structured (what/how/acceptance) from the API body
                 jira.go       optional ticket provider (was internal/jira; field id configurable)
```

Cross-cutting:
- **`context.Context` end to end** — request → service → runner; cancellation +
  shutdown drain.
- **Structured logging** (`slog`) with a request/execution id field.
- **Startup reconciliation** — mark orphaned `running`/`queued` rows `failed`
  (or `interrupted`).
- **Auth middleware** — single shared bearer token (self-host model); loud
  startup warning when unset. No per-user/multi-tenant auth in v1.
- **Backpressure policy** in the broker — bounded buffer with an explicit
  "dropped N lines" marker rather than a silent `default:`.
- **Forge selection** — derived from `repoUrl` host (github.com → GitHub); the
  PR-opening logic in `templates/runner-ship.md` moves behind the `Forge` seam so
  GitLab MRs slot in without prompt forks.

### API contract changes (breaking)
- ✅ `POST /api/v1/executions` → returns `201 Created` + `Location:
  /api/v1/executions/{id}`.
- ✅ **Flexible input:** accepts a free-form `instruction` *or* the structured
  `prompt` (`whats`/`hows`/`acceptances`) — at least one required. `ticketId` is
  optional metadata; a configured ticket source can *populate* the instruction
  later (the populate step is the deferred Jira-provider wiring).
- ✅ `POST /api/v1/executions/{id}/cancel` — cancels an in-flight run (`202`;
  `409` if not running, `404` if unknown).
- ✅ Reject `featureBranch ∈ {main,master}` and validate `repoUrl` at the edge
  (S4/C8).
- ✅ Versioned prefix `/api/v1/...`.

---

## 5. Roadmap (staged, each phase independently shippable)

Ordering rule: **build the safety net before refactoring; fix RCE before public.**

- **Phase 0 — Safety net & OSS basics** 🔴 ✅ *done*
  Tests for pure funcs (C7 fixed in passing) · CI (O3) · LICENSE (O1) · README
  w/ vision + security model (O2) · CONTRIBUTING + templates (O5).
- **Phase 1 — Security** 🔴 ✅ *done*
  Single bearer-token auth middleware (S1) · Git credential helper, drop
  token-in-URL (S3) · keep secrets out of `git add -A` via `.git/info/exclude`
  (S2) · validate repoUrl + branch guard (S4/C8) · Dockerfile + sandbox docs
  (O6/S5).
  > **Needs runtime verification** with a real private repo: the credential-helper
  > clone/push (S3) replaces the working token-in-URL flow and can't be
  > end-to-end tested without `claude` + a live repo. Easy to revert (isolated to
  > `cloneOrPull`). S2 mitigates the leak via `.git/info/exclude`; the fuller fix
  > (pass secrets via env, no file in the tree at all) is deferred to Phase 3.
- **Phase 2 — Robustness** 🟠 ✅ *done*
  Graceful shutdown + context (C1/C2) · startup reconciliation (C3) · surface
  DB errors (C4) · bounded broker w/ drop marker (C6) · prune repoLocks (C9).
  > Also fixed a pre-existing **data race**: the store shared `*Execution`
  > pointers with the handler, so a run goroutine's status update raced the
  > response encoder. `Save`/`Get`/`GetByTicketID` now store and return copies.
- **Phase 3 — Architecture & vision seams** 🟡 ✅ *done*
  Config struct + slog (A5/A7) ✅ · Repository interface + normalized schema
  (A2/A3) ✅ · split Store→repo+broker+core (A1) ✅ · split executor (A4) ✅ ·
  single Server + middleware (A6) ✅ · replace nodemon→air (A9) ✅ · address
  unbounded in-memory cache (C5, reads go straight to SQLite) ✅.
  **Vision-specific:**
  - Extract a **`Forge` interface** with a GitHub v1 implementation ✅
    (`internal/forge`: Matches/CloneURL/CredentialHelper/DetectPRURL/**PRWorkflow**,
    host-based selection). The provider-specific PR/MR-opening **workflow** is now
    behind the seam: `PRWorkflow()` supplies the Markdown injected at
    `{{FORGE_PR_WORKFLOW}}` in the prompt, so the template is provider-neutral and
    GitLab slots in with no template fork. The claude run still *opens* the PR
    (Go-driven `OpenOrReusePR` was tried and **rejected** — it conflicts with the
    in-run Jira "done" comment that needs the PR URL).
  - **Decouple Jira** ✅ — requests accept free-form `instruction` and/or
    structured `prompt`; `ticketId` is optional and the runner-ship template
    skips the Jira phases when absent. `internal/jira` is now **wired** as the
    optional ticket input provider (`handler.TicketProvider`): a ticketId on its
    own populates the instruction from the ticket when Jira is configured
    (A8 — repositioned and wired, not removed).

Each phase = a small series of reviewable PRs. The project stays releasable at
every step — no half-migrated state. The `Forge` and `input` seams (Phase 3) are
designed-in now but ship with one implementation each; GitLab + richer ticket
sources are post-v1 additions that touch no callers.

---

## 6. Decisions

**Settled (this session):**
- **Forge:** GitHub now, GitLab later — behind a `Forge` interface from day one.
- **Input:** free-form *and* structured; Jira optional, repositioned as an
  `input` provider (not deleted).
- **Users:** individual self-host → single shared bearer token, no multi-tenant.
- **Auth scope:** static bearer token is enough for v1 (resolves old Q2).
- **Jira:** wire it in as an optional provider (resolves old Q4).

**Still open:**
1. **License:** MIT (permissive, simplest) vs Apache-2.0 (permissive + patent grant)?
2. **API versioning:** introduce `/api/v1` now, or keep current paths and defer?
3. **Phase appetite:** stop after Phase 0–1 (publishable + safe), or go through Phase 3?
```
