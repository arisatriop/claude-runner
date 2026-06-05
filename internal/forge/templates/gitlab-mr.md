## Phase 6 — Open MR

Precondition: Phase 5 confirmed `{{FEATURE_BRANCH}}` exists on the remote. If it
does not, stop and fix the push first — an absent source branch is the most
common real cause of MR-creation failure.

Create a merge request from `{{FEATURE_BRANCH}}` into `{{ORIGIN_BRANCH}}`.

**Never use any MCP server for this (or any other) phase — MCP calls burn token
usage. Use the CLI / native HTTP only.** The GitLab token is in the environment
as `GITLAB_TOKEN`.

Derive the project path from `git remote get-url origin` — the
`group/.../repo` part, with any `.git` suffix and embedded credentials stripped.
The REST API needs it URL-encoded (slashes as `%2F`), e.g. `group%2Frepo`.

**First, check whether an MR already exists** for this source branch (it will on
a re-run of the same ticket). If one does, **reuse it** — take its `web_url` as
the MR URL and skip straight to Phase 7:

```bash
PROJECT="<url-encoded group%2F...%2Frepo>"
curl -sS --header "PRIVATE-TOKEN: $GITLAB_TOKEN" \
  "https://gitlab.com/api/v4/projects/$PROJECT/merge_requests?source_branch={{FEATURE_BRANCH}}&state=opened"
```

If the array is non-empty, reuse `.[0].web_url`. Only if it is empty do you
create a new MR below.

Try `glab` first (it reads `GITLAB_TOKEN` from the environment). **Never run
`glab auth login` or any other interactive command** — it blocks forever. If
`glab` is unauthenticated or unavailable, go straight to the REST fallback.

```bash
glab mr create --source-branch {{FEATURE_BRANCH}} --target-branch {{ORIGIN_BRANCH}} \
  --title "<title>" --description "<body>" --yes
```

If `glab` fails for any reason, fall back to the GitLab REST API — do not give up:

```bash
curl -sS -w '\n%{http_code}' --request POST \
  --header "PRIVATE-TOKEN: $GITLAB_TOKEN" \
  "https://gitlab.com/api/v4/projects/$PROJECT/merge_requests" \
  --data "source_branch={{FEATURE_BRANCH}}" \
  --data "target_branch={{ORIGIN_BRANCH}}" \
  --data-urlencode "title=<title>" \
  --data-urlencode "description=<body>"
```

On HTTP 201, read the MR URL from `web_url`. On any failure, **surface the actual
HTTP status and response body verbatim** — never guess the cause (e.g. 409 for an
existing MR — go back and reuse it; 404 for a missing source branch — go back to
Phase 5).

MR description must include:
- `## Jira ticket` — **only when `TICKET_ID` is not `_(none)_`** — a link to the
  ticket: `[{{TICKET_ID}}]($JIRA_URL/browse/{{TICKET_ID}})` (resolve `$JIRA_URL`
  from `config/.env`). Put this at the top of the description. Omit this section
  entirely when there is no ticket.
- `## Summary` — 1–3 bullets of what changed and why.
- `## Test plan` — checklist of test scenarios.
- `🤖 Generated with [Claude Code](https://claude.com/claude-code)`

Save the MR URL for Phase 7.
