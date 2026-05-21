# Runner Ship — Automated End-to-End Ticket Workflow

Rendered by claude-runner from the inputs it receives over the API. Placeholders
in `{{ … }}` are substituted at dispatch time.

## Operating mode

- Fully automated. Do **not** ask the user to confirm anything at any phase —
  proceed straight through.
- The repo is already cloned and checked out on `{{ORIGIN_BRANCH}}` (synced to
  `origin/{{ORIGIN_BRANCH}}`). Before doing anything else, prepare the feature
  branch:
  1. Check whether `{{FEATURE_BRANCH}}` exists locally
     (`git rev-parse --verify {{FEATURE_BRANCH}}`).
  2. If it exists, delete it: `git branch -D {{FEATURE_BRANCH}}`.
  3. Create it fresh from `{{ORIGIN_BRANCH}}` and check it out:
     `git checkout -b {{FEATURE_BRANCH}} {{ORIGIN_BRANCH}}`.

## Inputs

- TICKET_ID: `{{TICKET_ID}}`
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

## Phase 1 — Post "starting" comment to Jira ticket

Check if `.claude/commands/mark-as-start.md` exists in this repo.
- If it exists, read and follow it exactly.
- If not, POST a minimal ADF "🚀 Starting work" comment with the current
  timestamp to `$JIRA_URL/rest/api/3/issue/{{TICKET_ID}}/comment` using
  basic auth.

---

## Phase 2 — Implement

Ticket: `{{TICKET_ID}}`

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

```bash
git push -u origin {{FEATURE_BRANCH}}
```

---

## Phase 6 — Open PR

Create a PR from `{{FEATURE_BRANCH}}` into `{{ORIGIN_BRANCH}}` using
`gh pr create`.

PR body must include:
- `## Summary` — 1–3 bullets of what changed and why.
- `## Test plan` — checklist of test scenarios.
- `🤖 Generated with [Claude Code](https://claude.com/claude-code)`

Save the PR URL for Phase 7.

---

## Phase 7 — Post "done" comment to Jira ticket

Check if `.claude/commands/mark-as-done.md` exists.
- If it exists, read and follow it exactly, using the PR URL from Phase 6.
- If not, POST an ADF comment to
  `$JIRA_URL/rest/api/3/issue/{{TICKET_ID}}/comment` including: timestamp,
  branch link, summary of changes, commits list, PR URL, and 3–5 QA test
  steps inferred from the diff. Use proper ADF nodes — do **not** use wiki
  markup.

---

## Phase 8 — Transition ticket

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
