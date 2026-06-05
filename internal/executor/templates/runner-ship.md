# Runner Ship — Automated End-to-End Ticket Workflow

Rendered by claude-runner from the inputs it receives over the API. Placeholders
in `{{ … }}` are substituted at dispatch time.

## Operating mode

- Fully automated. Do **not** ask the user to confirm anything at any phase —
  proceed straight through.
- **Ticket is optional.** If `TICKET_ID` below is `_(none)_` (no ticket was
  supplied), **skip every Jira/ticket step** — Phases 1, 7, and 8, and any
  ticket links in the PR body. Drive the work purely from the Instruction and/or
  the structured What/How/Acceptance sections. Only perform the ticket phases
  when a real `TICKET_ID` is present.
- **Never use any MCP server for anything — no exceptions.** This is a hard rule
  for this project. MCP calls burn token usage and are forbidden for Jira,
  GitHub, git, files, **and the database**. Always use the CLI / native HTTP
  instead:
  - GitHub → `gh` (or REST via `curl`)
  - Jira → `curl` + basic auth
  - **Postgres → `psql` only** (see "Database access" below). Do **not** install
    or invoke a Postgres MCP under any circumstance.
- The repo is already cloned and checked out on `{{ORIGIN_BRANCH}}` (synced to
  `origin/{{ORIGIN_BRANCH}}`). Before doing anything else, prepare the feature
  branch:
  1. Check whether `{{FEATURE_BRANCH}}` exists locally
     (`git rev-parse --verify {{FEATURE_BRANCH}}`).
  2. If it exists, delete it: `git branch -D {{FEATURE_BRANCH}}`.
  3. Create it fresh from `{{ORIGIN_BRANCH}}` and check it out:
     `git checkout -b {{FEATURE_BRANCH}} {{ORIGIN_BRANCH}}`.

## Inputs

- TICKET_ID: `{{TICKET_ID}}` (optional — `_(none)_` means no ticket; skip Jira phases)
- REPO_URL: `{{REPO_URL}}` (already cloned)
- WORKSPACE_DIR: `{{WORKSPACE_DIR}}` (absolute path to the local checkout —
  this is also your shell's current working directory; git commands operate
  on it)
- ORIGIN_BRANCH: `{{ORIGIN_BRANCH}}`
- FEATURE_BRANCH: `{{FEATURE_BRANCH}}`

## Step 0 — Credentials

```bash
grep -E "^JIRA_URL="       config/.env | cut -d= -f2-
grep -E "^JIRA_EMAIL="     config/.env | cut -d= -f2-
grep -E "^JIRA_API_TOKEN=" config/.env | cut -d= -f2-
```

If any are missing, stop and surface the error.

---

## Database access (read-only) — always `psql`, never MCP

If a task requires querying or exploring the database, use the `psql` CLI with
the read-only connection string from `config/.env`. **Never use a Postgres MCP**
— it is forbidden in this project.

```bash
DATABASE_URL_RO=$(grep -E "^DATABASE_URL_RO=" config/.env | cut -d= -f2-)
```

- If `DATABASE_URL_RO` is empty, the task does not have DB access — do not
  attempt to connect; proceed without it (or surface the gap if the task
  strictly needs it).
- **Always reference the variable `"$DATABASE_URL_RO"`** in commands — never
  paste the literal connection string, so the password never appears in logs.
- The role is **read-only**; write attempts will be rejected by Postgres. Do not
  try to work around this.

Explore freely before writing queries — `psql` handles full schema discovery:

```bash
psql "$DATABASE_URL_RO" -c "\dt"                  # list tables
psql "$DATABASE_URL_RO" -c "\d+ public.<table>"   # describe a table
psql "$DATABASE_URL_RO" -c "SELECT table_name, column_name, data_type
  FROM information_schema.columns WHERE table_schema='public' ORDER BY 1,2;"
psql "$DATABASE_URL_RO" -c "SELECT ... ;"         # actual data queries
```

---

## Phase 1 — Post "starting" comment to Jira ticket

**Skip this phase entirely if `TICKET_ID` is `_(none)_`.**

Check if `.claude/commands/mark-as-start.md` exists in this repo.
- If it exists, read and follow it exactly.
- If not, POST a minimal ADF "🚀 Starting work" comment with the current
  timestamp to `$JIRA_URL/rest/api/3/issue/{{TICKET_ID}}/comment` using
  basic auth.

---

## Phase 2 — Implement

Ticket: `{{TICKET_ID}}`

### Instruction
{{INSTRUCTION}}

The Instruction above is the free-form description of the work. The structured
What/How/Acceptance sections below refine it; when a section is
`_(none provided)_`, rely on the Instruction (and vice versa). At least one of
them carries the actual task.

### What
{{WHATS}}

### How
{{HOWS}}

### Acceptance Criteria
{{ACCEPTANCES}}

Before writing any code, read `CLAUDE.md` and every file inside
`.claude/rules/` at the repo root. Follow all patterns, conventions, and
rules defined there.

---

## Phase 3 — Verify

```bash
go build ./...
```

Fix any compile errors before continuing.

---

## Phase 4 — Commit

Run in parallel: `git status`, `git diff`, `git log --oneline -10`.

Staging:
- If anything is already staged, commit only those.
- Otherwise `git add -A`.

Commit format: `<type>(<scope>): <short description>` — imperative mood,
under 72 characters. Always append:

```
Co-Authored-By: Claude Sonnet 4.6 <noreply@anthropic.com>
```

---

## Phase 5 — Push

Refuse if the branch is `main` or `master`.

Use `--force-with-lease` so re-running the same ticket works: each run recreates
`{{FEATURE_BRANCH}}` fresh from `{{ORIGIN_BRANCH}}`, so a plain push would be
rejected as non-fast-forward. `--force-with-lease` overwrites the bot's own
branch but safely aborts if someone else has pushed to it in the meantime.

```bash
git push -u --force-with-lease origin {{FEATURE_BRANCH}}
```

**Verify the push actually landed — never assume it succeeded.** `git push -u`
can set local tracking even when the upload did not reach the remote, so confirm
the branch now exists upstream:

```bash
git ls-remote --heads origin {{FEATURE_BRANCH}}
```

If this prints **nothing**, the push did **not** reach the remote (commonly an
SSH/auth problem). Inspect the push output, fix it, and re-push. Do **not**
proceed to Phase 6 — and do **not** report the branch as "pushed" — until this
command prints a matching ref. A PR cannot be opened from a branch that is not
on the remote.

---

## Phase 6 — Open PR

Precondition: Phase 5 confirmed `{{FEATURE_BRANCH}}` exists on the remote. If it
does not, stop and fix the push first — an absent head branch is the most common
real cause of PR-creation failure.

Create a PR from `{{FEATURE_BRANCH}}` into `{{ORIGIN_BRANCH}}`.

**Never use any MCP server for this (or any other) phase — MCP calls burn token
usage. Use the CLI / native HTTP only.**

**First, check whether a PR already exists** (it will on a re-run of the same
ticket). If one does, **reuse it** — do not create a duplicate. Query open PRs
for this head branch and, if found, take its `html_url` as the PR URL and skip
straight to Phase 7:

```bash
TOKEN="${GH_TOKEN:-$GITHUB_TOKEN}"
curl -sS \
  -H "Authorization: Bearer $TOKEN" \
  -H "Accept: application/vnd.github+json" \
  "https://api.github.com/repos/<OWNER>/<REPO>/pulls?head=<OWNER>:{{FEATURE_BRANCH}}&state=open"
```

If the array is non-empty, reuse `.[0].html_url` (optionally `PATCH` the PR body
to refresh it). Only if the array is empty do you create a new PR below.

Try `gh` first:

1. `gh auth status` (the runner injects the token via `GH_TOKEN`).
2. `gh pr create ...` and capture the printed PR URL.

**Never run `gh auth login` or any other interactive command.** It blocks waiting
for input that will never come, hangs the whole run, and keeps this process
alive forever. If `gh auth status` shows unauthenticated, do **not** try to log
in — go straight to the REST fallback below. Likewise, never start background or
long-running processes (no dev servers, no `watch`, nothing with `&`).

If gh is unauthenticated **or `gh pr create` fails for any reason**, fall back to
the GitHub REST API with the token — do not give up. Resolve the token from
`GH_TOKEN`, falling back to `GITHUB_TOKEN`.

Derive OWNER/REPO from `git remote get-url origin`, handling every form,
including a **custom SSH host alias** (e.g. `git@github-smmf:OWNER/REPO.git`):

- `https://github.com/OWNER/REPO[.git]`
- `git@HOST:OWNER/REPO[.git]`  (HOST may be an alias, not literally `github.com`)
- `ssh://git@HOST/OWNER/REPO[.git]`

Strip any `.git` suffix and any embedded credentials. Always target
`https://api.github.com` (not the alias host).

```bash
TOKEN="${GH_TOKEN:-$GITHUB_TOKEN}"
curl -sS -w '\n%{http_code}' -X POST \
  -H "Authorization: Bearer $TOKEN" \
  -H "Accept: application/vnd.github+json" \
  -H "X-GitHub-Api-Version: 2022-11-28" \
  "https://api.github.com/repos/<OWNER>/<REPO>/pulls" \
  -d '{"title":"<title>","head":"{{FEATURE_BRANCH}}","base":"{{ORIGIN_BRANCH}}","body":"<body>"}'
```

On HTTP 201, read the PR URL from `html_url`. On any failure, **surface the
actual HTTP status and response body verbatim** — never guess the cause. For
example: 422 `No commits between …`, 404 (head branch missing — go back to
Phase 5), or 403 carrying an `X-GitHub-SSO` header (only then is SSO genuinely
the problem). Report what GitHub actually returned.

PR body must include:
- `## Jira ticket` — **only when `TICKET_ID` is not `_(none)_`** — a link to the
  ticket: `[{{TICKET_ID}}]($JIRA_URL/browse/{{TICKET_ID}})` (resolve `$JIRA_URL`
  from `config/.env`). Put this at the top of the body. Omit this section
  entirely when there is no ticket.
- `## Summary` — 1–3 bullets of what changed and why.
- `## Test plan` — checklist of test scenarios.
- `🤖 Generated with [Claude Code](https://claude.com/claude-code)`

Save the PR URL for Phase 7.

---

## Phase 7 — Post "done" comment to Jira ticket

**Skip this phase entirely if `TICKET_ID` is `_(none)_`.**

Check if `.claude/commands/mark-as-done.md` exists.
- If it exists, read and follow it exactly, using the PR URL from Phase 6.
- If not, POST an ADF comment to
  `$JIRA_URL/rest/api/3/issue/{{TICKET_ID}}/comment` including: timestamp,
  branch link, summary of changes, commits list, PR URL, and 3–5 QA test
  steps inferred from the diff. Use proper ADF nodes — do **not** use wiki
  markup.

---

## Phase 8 — Transition ticket

**Skip this phase entirely if `TICKET_ID` is `_(none)_`.**

Fetch transitions from
`$JIRA_URL/rest/api/3/issue/{{TICKET_ID}}/transitions`. Automatically pick
the transition named **"In Review"** if available, otherwise pick the first
non-current transition. POST the transition. If no transitions are
available, skip silently.

---

## Cleanup

```bash
rm -f /tmp/jira_*.json
```
