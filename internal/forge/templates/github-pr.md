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
