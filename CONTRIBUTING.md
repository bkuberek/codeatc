# Contributing to CodeATC

Thank you for helping. This guide covers the toolchain, the checks a change must pass, and the workflow. Report security problems as [SECURITY.md](SECURITY.md) describes, not in a public issue or pull request.

## Toolchain

| Tool | Version | Needed for |
|---|---|---|
| Go | 1.26.12, pinned in `go.mod` and `mise.toml` | Everything. `mise install` in the repository installs it |
| tmux | Any recent release | The tests of the tmux adapter, launching and attaching, which run against real tmux on a disposable socket |
| Git and Perl | As shipped by macOS or your Linux distribution | `make hygiene` |
| golangci-lint | v2.15, the version CI runs | `make lint` (it builds the `browser` tag too) and `make fmt` |
| Node.js | A release with the built-in test runner (`node --test`) | The web UI's unit tests |
| Postgres server binaries (`initdb`, `pg_ctl`) | 16 or later | Optional: the suite on Postgres without a running server |
| Chromium or Chrome | Any recent release | Optional: the browser tests |

The release binaries build with `CGO_ENABLED=0`, so no C toolchain is needed.

## Build

```bash
make build
```

The binaries `atc-tower`, `atcd` and `atc` are in `bin/`, with `lab`, a link to `atc` that the compatibility layer keeps until v1.0.0.

## Tests

### The Go suite

```bash
make test
```

`make test` runs `go test -race ./...`. On SQLite, the default, the whole suite needs only Go and tmux: each test gets a fresh SQLite file in its temporary directory. Tests that touch tmux or SSH run against real tmux and a disposable directory; a stub alone does not count as passing.

### The suite on Postgres

CI runs the whole suite a second time on Postgres. To do the same locally, use one of these:

- **An existing server.** Set `ATC_TEST_DATABASE_URL` to a URL of a database the tests may use to create and drop their own databases:

  ```bash
  ATC_TEST_DATABASE_URL='postgres://postgres:postgres@localhost:5432/postgres?sslmode=disable' make test
  ```

- **A disposable cluster.** Set `ATC_TEST_BACKEND=postgres` with `initdb` and `pg_ctl` on your `PATH`. The tests start a cluster on a free loopback port and remove it when the test binary exits.

On SQLite, the few tests about Postgres itself are skipped. On Postgres, a test that finds no server is skipped; set `ATC_TEST_REQUIRE_DATABASE=1`, as CI does, to make it fail instead. `internal/store/storetest` documents these variables.

### CI jobs

CI splits the suite into jobs that fail, and are rerun, on their own: `unit` and `system` (the packages whose tests start tmux, the fake agent or sign-in CLIs, `atcd`, the console or the demo), each on SQLite and on Postgres for the packages that use the store and once for the others, and `browser` on each backend. [deployment.md, "Continuous integration"](docs/specs/deployment.md#continuous-integration) lists them. To run one job's tests:

```bash
make test-group GROUP=unit DATABASE=db       # the unit packages that use the store, on SQLite
make test-group GROUP=system DATABASE=none   # the system packages without a database
scripts/test-packages.sh check               # every package with its group
```

In CI each test job runs `go test -json` through `scripts/testreport`, which prints what `go test` would, lists the failed and the 10 slowest tests in the job's summary, and uploads the JSON stream as an artifact. When a CI run fails, the CI failure ledger opens or comments on one GitHub issue per failed test, labeled `ci-failure` ([deployment.md, "CI failure ledger"](docs/specs/deployment.md#ci-failure-ledger)): a rerun that passes does not make the failure go away. To get the same report locally, `make test-group GROUP=unit DATABASE=none TEST_JSON=/tmp/go-test.json`.

A new package needs nothing: it is a unit package, on the backends when its tests use `internal/store/storetest`. One whose tests start real processes belongs in the `system` list of `scripts/test-packages.sh`.

Every night the soak (`.github/workflows/soak.yml`) runs the `system` and `browser` jobs three times each on both backends against `main`, to catch the flakes a single run misses; its failures go to the same ledger ([deployment.md, "Nightly soak"](docs/specs/deployment.md#nightly-soak)). Run it by hand with `gh workflow run soak.yml`, or `--ref <branch>` for a branch.

### Quarantining a flake

Only a triaged issue labeled `flake` (never `bug`) permits quarantine. Add one line to `scripts/quarantine.txt`: `package TestName issue-number owner YYYY-MM-DD`. Use a module-relative package, an exact top-level test name, a repository issue number and a GitHub login. The UTC expiry is inclusive, at most seven days ahead; never quarantine a package. Reviewers check the issue's evidence and owner. CI checks its labels with the default read token.

`make test-group` and `make test-browser` skip that test only in its package. The non-required `quarantine` jobs run exactly the list on every CI run and report failures to the ledger. Run `make test-quarantine` locally (SQLite), or `make test-quarantine QUARANTINE_BACKEND=postgres` with the test database configured. An empty list changes no required test selection and runs no quarantine tests.

The stdlib-only Go helper `scripts/quarantine` needs only the existing Go toolchain. `scripts/test-packages.sh check` (also run by `make lint`) refuses expired entries, dates beyond seven days, missing issues or owners, patterns and nonexistent tests. Fix the test before expiry, or delete it with a note in the spec it covered. [deployment.md, "Test quarantine"](docs/specs/deployment.md#test-quarantine) defines the format and release-trigger caveat.

### Stress gate

A test that touches real processes, tmux, a browser, timers or concurrency must pass many times in a row on a loaded machine before it merges. A test that waits waits on a condition, never on a fixed sleep; a longer sleep or a bigger timeout is never the fix for a flaky test.

`make lint` refuses `time.Sleep` in a test file (`forbidigo`). Poll with `testwait.Until(guard, interval, condition)` from `internal/testwait`; to show that something did not happen, wait for the code under test to go round its loop (the delivery tests count the passes that read the sessions) rather than for time to pass; for a timer, inject the clock or run the test in a `testing/synctest` bubble. The files `.golangci.yml` still exempts are the remaining debt: take a file's line out when you remove its last sleep, and never add one. A test that needs one operating system calls `testos.Only(t, "darwin")` (`internal/testos`); the gate reports it as "not stressed: needs darwin" on Linux instead of failing it, and you run `make stress` on that OS. Any other skip on every backend fails the gate. A JavaScript test under `web/` bounds work the same way: it counts operations through a hook (`scanStep` in `markdown.js`), never elapsed time.

```bash
make stress                                  # the tests this branch added or changed, 20 times each
STRESS_COUNT=50 make stress                  # 50 times each
STRESS_ARGS='-b origin/release/v1.2' make stress
scripts/stress.sh -run '^TestAZombieSessionEnds$' ./internal/discovery
```

`scripts/stress.sh` compares the working tree with the merge base of `origin/main` and selects each test whose function changed, or that reaches, in its package's test files, a helper that changed; a new test file counts whole. It builds each package's test binary with `-race`, then runs the selected tests with `-count` on two CPUs (`taskset`, `STRESS_CPUS` to choose them) beside one busy loop per CPU, and prints the failures and where it kept their logs. A package whose runs pass no test, because the pattern matches none or every run skips, fails the gate; skipped runs are listed with their reason. Changes outside test files are not traced: name the tests they touch with `-run`. The tests get your environment: set `ATC_TEST_DATABASE_URL` for Postgres, and `ATC_BROWSER_TESTS=1` with `ATC_BROWSER_PATH` for browser tests. Keep `TMPDIR` short, such as `/tmp`: the tests' tmux and `atcd` sockets live under it, and a Unix socket path is at most 108 bytes.

On pull requests and manual dispatches, required CI selects the complete plan with `scripts/stress.sh -direct -b origin/<base>`: only tests whose own lines changed (new files whole), with 20 Go runs or 10 browser runs, `-race`, two loaded CPUs, SQLite and Postgres and Chrome stable. Quarantined tests are excluded. A docs-only change finishes selection without installing Chrome. Manual dispatches accept optional `stress_tests` exact test names, using the same validation as `Stress-Tests`, and resolve the open PR at the dispatched head with the default read token and use its base and description. With no open PR they use `origin/main` and an empty description; ambiguous PR matches fail closed. The required `tests` check accepts skipped stress after successful selection of an empty plan and a passing results check, or on a push to `refs/heads/main` with selection skipped. Keep `tests` unique across workflows because branch protection matches check names across events. Local helper-aware selection stays unchanged.

For a helper or product-code change, add a line to the pull-request description:

```text
Stress-Tests: TestAlpha TestBeta
```

Use exact existing top-level test names, separated by spaces or commas; multiple lines combine. No regular expressions, subtest paths or shell syntax. Unknown or invalid names fail safely. These names add to, never replace, changed tests. Reviewers check the selection. CI balances individual repetitions of the complete selection into at most eight chunks per backend; one test may share its runs across chunks. Chunk plans carry an explicit run count, and verification sums counts per test and backend, requiring exactly ten browser or twenty Go runs on both. Each chunk has a 25-minute job limit (22 minutes for builds and runs). Every test must pass all rounds on at least one backend and fail on neither; a test skipped on both fails by name. An oversized selection fails with the full list, never a sample. [deployment.md](docs/specs/deployment.md#pull-request-stress-gate) defines the contract.

### The web UI

```bash
node --test web/app/*.test.js
```

### Browser tests

The browser tests drive headless Chromium and sit behind the build tag `browser`:

```bash
go test -tags browser ./internal/integration/browser/
```

They find Chromium through `ATC_BROWSER_PATH`, then a Chromium or Chrome on your `PATH`, then Playwright's headless shell in its cache. Without a browser they are skipped; `ATC_BROWSER_TESTS=1` makes a missing browser fail the run. `ATC_BROWSER_BUDGET=1` enforces the performance budgets of `TestTheRadarDrawsAThousandBlips`, which otherwise only records its timings; the nightly soak sets it.

### Setup against real services

`scripts/ci-setup-local.sh` runs `atc-tower setup local` against a real systemd user manager. It installs real user units for the user that runs it, so run it only on a throwaway machine or container, never on your own account.

## Lint and format

```bash
make lint
make fmt
```

## Hygiene check

The repository carries no personal or private data: no home paths, no private network names, no private repository URLs. `make hygiene` runs `scripts/hygiene.sh` and lists every match. To check other paths, give them to the script:

```bash
scripts/hygiene.sh docs README.md
```

The script reads only files Git tracks, so `git add` a new file before you check it.

- **Without a private denylist**, the check runs the generic rules only. Set `ATC_HYGIENE_DENYLIST=` (empty) to force that.
- **With a private denylist**, it also matches your own terms: names, host names, private projects. Keep the file outside the repository, at `~/.config/codeatc/hygiene-denylist` or at the path in `ATC_HYGIENE_DENYLIST`. A match is reported by the rule's line number, never by the text it matched.

[deployment.md, "Hygiene check"](docs/specs/deployment.md#hygiene-check) defines the rules and the denylist format. Tests and fixtures use placeholders: `/home/user/`, `console.example.ts.net`, `example/repo`, and machine names such as `alpha` and `beta`.

## Fixtures for a new agent version

Session discovery is tested against redacted captures of real Claude Code and Codex sessions in `testdata/fixtures/<provider>/<version>/<os>/<case>/`. An agent session on a version with no capture carries the warning `untested_version`.

### Weekly check

Every week, check the newest releases against the fixtures:

```bash
make cli-versions
```

The command (`atcd fixtures versions`) reads the newest Claude Code version from npm and the newest Codex version from GitHub releases, and prints each next to the tested versions of each OS. It installs nothing. When its last line says `to certify: ...`, certify that version on Linux and on macOS by the steps below, and pin it on the machines only after it is certified and merged.

### To add a CLI version

1. Install the candidate beside the version the machine runs, with a path of its own, so a running session and the pinned default stay as they are:

   ```bash
   mise install codex@<version>
   "$(mise where codex@<version>)/bin/codex" --version
   mise install claude@<version>
   "$(mise where claude@<version>)/claude" --version
   ```

   Start the candidate by that path, never by the shim or the name on `PATH`, and never with the native Claude Code installer, which switches the default `claude` on the machine. Leave the running sessions alone.
2. Start a session of the candidate in tmux, in a scratch repository, and bring it to the state the case names (for example `idle` or `waiting-permission`). Every case comes from a new session of the candidate; an old session of another version proves nothing. Stop the scratch sessions when the captures are done.
3. Capture it on the machine where it runs:

   ```bash
   atcd fixtures capture --provider claude --case idle --pid <claude pid> \
     --out testdata/fixtures/claude/<version>/<os>/idle/
   atcd fixtures capture --provider codex --case no-daemon-idle --thread <thread id> \
     --out testdata/fixtures/codex/<version>/<os>/no-daemon-idle/
   ```

   The tool redacts by allowlist and runs the redaction check on its own output. Read every file it wrote before you commit it anyway.
4. Add the version to `TestedVersions` in `internal/discovery/tested_versions.go`.
5. Write the golden output with `go test ./internal/discovery/... -update`, read the diff, and run the suite again without `-update`.
6. List the version in the README's tested versions.

[session-discovery.md, "Test fixtures"](docs/specs/session-discovery.md#test-fixtures) defines the cases, the files of a case and the redaction rules.

## Workflow

- **Specs first.** The [specs](docs/specs/README.md) are the source of truth. When the code and a spec disagree, fix the code or update the spec in the same change; never leave them out of sync. A change in behavior starts with the spec.
- **Branches.** Work on a feature branch and open a pull request against `main`.
- **Commits.** Use [Conventional Commits](https://www.conventionalcommits.org/): `feat(console): ...`, `fix(atcd): ...`, `docs(specs): ...`, `test: ...`.
- **Task records.** A task of more than a small fix gets a record in `odd/tasks/` and one commit, as [odd/README.md](odd/README.md) describes.
- **Code from RopeShift.** Code copied from RopeShift keeps a header comment with its original path and commit.
- **Secrets.** Never commit, print or log a secret, a provider credential, `~/.codex/auth.json`, or a file under `~/.claude/sessions/*.key`.

Before you open a pull request, run:

```bash
make build test lint hygiene stress
node --test web/app/*.test.js
```

The stress gate guards against accidental regressions. PR workflows, selection tools, quarantine and result verification come from the PR itself; this is not a boundary against hostile contributions. Reviewers must inspect changes to `.github/workflows/`, `scripts/stress*`, `scripts/changedtests`, and `scripts/quarantine.txt`. Each nonempty chunk runs on both backends; the aggregate requires successful selection and results verification, with empty plans accepted. The plan records its attempt and chunk matrix. Reruns use the latest result at or after that attempt per planned backend/chunk; older results and unplanned chunks are ignored, and missing planned chunks fail.

Selection runs early. Planning waits for the Go and browser jobs and uses elapsed times from the latest successful main push run, then this run's unit/system/browser artifacts for tests main has not measured. Each test plans at the larger of the two sources (a change that slows a test plans with its own duration); each source uses the larger backend duration times a load factor (2.5 for browser tests, 1.0 for Go tests), rounded up. Missing measurements from both sources retain defaults (240 seconds for browser tests, 10 seconds for Go tests). Two browser tests unmeasured by both sources can fill several chunks at the conservative default. Chunks target 1100 estimated seconds within the unchanged 1320-second runtime budget. A PR's durations affect only its own plan: understated estimates hit the runtime deadline and fail closed, and verification still requires every repetition. Artifact bytes and parsed durations remain bounded.

### Bounded container database

`scripts/test-postgres.sh start` starts a disposable, labeled Postgres container with tmpfs storage and a maximum lifetime of one day. It prints the container ID; stop that exact ID after testing. `scripts/test-postgres.sh cleanup` reports labeled containers older than one day; `cleanup --stop` stops only those containers. It never selects containers by name. Run cleanup before starting a new test database.
