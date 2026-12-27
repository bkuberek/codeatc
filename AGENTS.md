# AGENTS.md

Instructions for coding agents working in this repository.

## Project

CodeATC is a Go project: a console server (`atc-tower`), a machine daemon (`atcd`), and a CLI and MCP server (`atc`). Read [docs/PRD.md](docs/PRD.md), [docs/specs/README.md](docs/specs/README.md), and [docs/plan.md](docs/plan.md) before changing anything. [CONTRIBUTING.md](CONTRIBUTING.md) lists the toolchain and the checks.

## Rules

- The specs are the source of truth. When code and a spec disagree, fix the code or update the spec in the same change; never leave them out of sync.
- Code copied from RopeShift keeps a header comment with its original path and commit (`a830cb4`). Copy only what the specs list.
- Never read other processes' environments or print environment values, `/proc/*/environ`, `ps e` output, or credential files; list variable names only.
- Never print, log, or commit secrets, provider credentials, `~/.codex/auth.json`, or files under `~/.claude/sessions/*.key`.
- Tests that touch tmux or SSH run against real tmux and a disposable directory; stubs alone don't count as passing.
- A test waits on a condition, never on a sleep; a longer sleep or timeout never fixes a flaky test. `make stress` must pass for every test you add or change that touches real processes, tmux, a browser, timers or concurrency: 20 runs in a row under CPU load with `-race` ([CONTRIBUTING.md, "Stress gate"](CONTRIBUTING.md#stress-gate)).
- `make hygiene` must pass, with the private denylist when one is configured. Tests, fixtures, docs and task records use placeholders (`/home/user/`, `console.example.ts.net`, `example/repo`, machines `alpha` and `beta`), never real host names, home paths, people or private repositories.
- A task gets a record in `odd/tasks/` and one commit, as [odd/README.md](odd/README.md) describes.
- Conventional Commits, feature branches, no AI attribution.
