# E1 GitHub tracker

Branch `feat/github-tracker`. Specs: [work](../../docs/specs/work.md), [proposal 0003](../../docs/proposals/0003-trackers-and-work.md), and [coordinators](../../docs/specs/coordinators.md).

## Scope

Add read-only GitHub Issues and Projects v2 tracking on the tracker machine, tracker settings, issue and branch patterns, and the coordinator brief fragment. This lets the owner see GitHub work without transferring credentials to the console. Agents keep changing issues with their own tools. Credentials stay on the tracker machine; tests use invented repositories and fake GitHub responses.

## Decisions

Use the existing tracker configuration for the optional project, fixed API base URL, and local credential file path. Migration 0031 widens the tracker constraint in both database backends for GitHub, Linear, YouTrack, and Jira, shared by the four phase E tasks. Per-kind registered protocol validators, shared configuration fields and a Settings field-group seam let each task add its reader independently. A shared remote package reads private host-bound TOML credential files (`kind`, `url`, `token`, optional `username`) and makes bounded HTTPS JSON/GraphQL requests; redirects are refused and errors expose only codes. Projects show issue-backed items only; scan at most 500 project items so older closed content cannot cause an unbounded read. Closed issue state wins over project Status overrides.

## Tests

Go tests run with a temporary home and Go 1.26.12. GitHub tests use recorded invented responses, fake gh, and injected transports, never a real account or network API.

- `go test -race ./...`: 54 packages pass. The only failure is the documented local `TestInstallScriptShellcheck`, caused by an invalid shellcheck shim. No other assertion or race failure is reported.
- `go test -tags browser ./internal/integration/browser/ -count=1`: the full browser suite passes with Chromium required.
- `node --test web/app/*.test.js`: all 287 tests pass.
- `mise x golangci-lint@2.15.0 -- golangci-lint run`: zero issues.
- Postgres in a disposable Docker tmpfs: store, coordinators, work, terminal, and integration race suites pass. The first store run exposed one older migration test that still treated GitHub as an unknown kind; it now checks an unsupported kind instead. The full store suite passes after that correction.
- Reader tests cover repository and project mappings, unused Status options, qualified IDs, open blockers outside the snapshot, detail confinement, the 500-item cap, the 14-day closed window, repeated cursors, backoff, gh preference, credential rotation, and fallback without network access. Shared transport tests cover permissions, symlinks, kind and API-base binding, redaction, redirects, response caps, callback signatures, error headers, gateway paths, and retry bounds.
- Brief goldens cover repository and project trackers for launched and adopted coordinators, including `tracker.find` overrides. GitHub issue, branch, progress, and unambiguous session joins pass their focused tests.
- The supervised cycle runs the real `atc` CLI from the coordinator’s real tmux pane, obtains owner approval, starts a managed fake-provider worker in a disposable Git worktree on `lab/issue-1`, and records CLI progress. Git fetches stay within the disposable local origin. Launch scenes report their actual temporary home so worktree placement stays inside the fixture; cleanup owns all test processes and sockets. The cycle passes on SQLite and in the Postgres integration suite.
- Desk and phone browser tests read Test connection, map and save an unused project Status option, and show GitHub items without horizontal page overflow. The requested screenshots are `e1-desk-settings.png`, `e1-phone-settings.png`, `e1-desk-work.png`, and `e1-phone-work.png`, in the externally supplied `ATC_BROWSER_SHOTS` directory.
- Post-commit `make hygiene` passes with the private denylist. The forbidden ancestry check fails as required before every push.

## Not done

Other API trackers are separate tasks. No live GitHub account or issue mutation is used for verification; the supervised cycle uses recorded GitHub data and a disposable local repository. The machine-local shellcheck shim remains outside this task.
