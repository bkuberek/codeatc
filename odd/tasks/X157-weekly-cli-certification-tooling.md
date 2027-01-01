# X157 Tooling and docs for the weekly CLI certification

Branch `feat/x157-weekly-cli-certification`. Specs: session-discovery.md ("Test fixtures"), architecture.md (repository layout). Guide: CONTRIBUTING.md ("Fixtures for a new agent version"). Builds on X156.

## Scope

Claude Code and Codex release often, and a session on a version with no fixtures carries `untested_version` on the Machines page. The maintainers check the newest releases against the fixtures every week and certify any newer one, as X156 did. This task makes that check one command and writes the procedure down.

- **`atcd fixtures versions`, and `make cli-versions`.** It reads the newest Claude Code version from the `latest` dist-tag of the `@anthropic-ai/claude-code` npm package and the newest Codex version from the latest GitHub release of `openai/codex` (`rust-v0.180.0` is 0.180.0), and prints each next to the `TestedVersions` of each OS with a status: `tested`, `newer` or `untested`. The last line names what to certify, or says nothing is newer. It reads the network and nothing else: no install, no credentials, no home directory. The code is `internal/fixtures/upstream`; the client takes its two URLs so the tests run against local servers.
- **CONTRIBUTING.md.** "Fixtures for a new agent version" gains the weekly check and the side-by-side candidate install (`mise install codex@<version>` and `mise install claude@<version>`, each started by the path `mise where` prints, never by the shim, never with the native Claude Code installer), new sessions in scratch repositories, and the order of the capture steps.
- The spec describes the command and the package in the repository layout.

## Decisions

- A source is the `latest` dist-tag, not `stable`: the weekly check is about the newest release. npm's `stable` tag was behind the tested version when this was written.
- A pre-release or non-numeric tag is refused, not read as a version: GitHub's `releases/latest` never returns one, and a misread tag would send a worker to certify a version that does not exist.
- Status is per OS, because a fixture set is per OS: a version is `tested` when it is listed for that OS, `newer` when it is above every listed version, and `untested` when it is below one and unlisted.
- When one source fails, the command prints the other provider's rows, names the failure on standard error and exits 1, so the weekly check never reads a half-answer as "nothing newer".
- `to certify` lists a provider only when its newest release is `newer` on some OS. An older release that has no fixture set stays in the table as `untested` and is never a candidate: certifying below a tested version would add nothing the newer fixtures do not cover.
- GitHub is read without a token (60 requests an hour per address); a weekly check needs one.

## Tests

- `go test -race ./internal/fixtures/... ./cmd/atcd/`: the version comparison is numeric (`2.1.99` is below `2.1.353`), the status of each case, a table and a summary line for tested and untested sets and for no fixtures at all, and an older untested release (Codex 0.179.0 against 0.180.0 on both OSes) reading `nothing newer`, both sources read from fake servers, refused tags and non-JSON bodies, and one failing source keeping the other's rows with exit 1. The command tests fail on the base: `atcd fixtures versions` was a usage error there.
- A run against the real sources on macOS printed Claude Code 2.1.358 as `newer` on both OSes and Codex 0.180.0 as `tested`, and exited 0.
- On macOS, `mise install claude@2.1.358` put the binary at `$(mise where claude@2.1.358)/claude`, left `~/.local/bin/claude` on its pinned version, and the Codex install at `$(mise where codex@0.180.0)/bin/codex` matched the documented layout. The test install was removed.

## Not done

- The weekly schedule itself, and the pin of a certified version on the machines, belong to the maintainers' tooling outside this repository.
