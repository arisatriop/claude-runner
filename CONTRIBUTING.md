# Contributing to Claude Runner

Thanks for your interest in improving Claude Runner! This project is intentionally
small and we want it to stay approachable. Contributions of all sizes are welcome
— bug reports, docs, tests, and code.

## Ground rules

- Be respectful and constructive. Assume good intent.
- Keep changes focused: one logical change per pull request.
- Discuss large or breaking changes in an issue **before** opening a PR.

## Development setup

You'll need **Go 1.25+**. To run the service locally you'll also want the
[`claude`](https://claude.com/claude-code) CLI, `git`, and `gh` on your `PATH`
(see the [prerequisites](README.md#prerequisites)).

```bash
git clone https://github.com/<you>/claude-runner.git
cd claude-runner
cp .env.example .env   # fill in what you need
make check             # fmt-check + vet + build + test
```

## Before you open a PR

Run the same checks CI runs:

```bash
make check
```

This must pass:

- `make fmt-check` — code is `gofmt`-clean (run `make fmt` to fix).
- `make vet` — `go vet ./...` is clean.
- `make build` — the project compiles.
- `make test` — all tests pass.

CI also runs `make lint` (golangci-lint). It is not part of `make check` so you
don't need the tool installed to contribute, but it's worth running locally if
you have it ([install guide](https://golangci-lint.run/welcome/install/)).

Please **add or update tests** for behavior you change. The pure functions
(prompt rendering, URL rewriting, store round-trips) are easy to test and a great
place to start — see the existing `*_test.go` files for the style.

## Commit messages

Use a short, imperative summary, ideally `<type>(<scope>): <description>`, e.g.
`fix(store): surface DB write errors`. Keep the subject under ~72 characters.

## Pull requests

- Fill in the PR template.
- Link any related issue.
- Describe how you verified the change.

## Architecture & direction

The current design, known gaps, and the planned target architecture are
documented in [`ARCHITECTURE-AUDIT.md`](ARCHITECTURE-AUDIT.md). If you're looking
for something impactful to work on, the roadmap items there are a good map.

## Reporting security issues

Because Claude Runner runs an autonomous agent with broad host access, please be
mindful when reporting security-sensitive issues. For anything that could be
abused, avoid posting a public exploit; open a minimal issue and we'll coordinate
details privately.

## License

By contributing, you agree that your contributions will be licensed under the
project's [MIT License](LICENSE).
