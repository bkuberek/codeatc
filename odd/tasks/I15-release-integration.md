# I15 Release integration

Branch `release/v0.15.0`. Specs: notifications.md, work.md, roles.md, metrics.md, coordinators.md, terminal.md, session-discovery.md, console-api.md, data-model.md, security.md, and demo.md.

## Scope

Integrate additional notification channels, the GitLab tracker, role machine selection, subscription attribution, idle worker supervision, Codex turn-state detection, reviewed clear-input support, session project sectors, and refreshed demo fixtures. Each source branch retains its own merge commit in that order. Additional merges integrate X12’s Work-hub initialization and browser reload fixes, then G17’s phone-landscape radar layout last.

Pre-merge review covers account fingerprint and secret handling, idle-stop eligibility and grace, composer clearing, turn-state evidence, machine selection, notification destination validation and STARTTLS, and daemon-local GitLab credentials. A follow-up integration regression identifies historical subscription readings influencing current launch decisions. X12 review checks that only successfully initialized hubs become shared and that browser waits retry only navigation-context errors within a bounded deadline.

## Decisions

Keep the existing UI omission regression alongside the new GitLab Settings tests. Combine the migration table expectations, retaining subscription tables and adding idle-worker watches. Combine the radar selection contract with the clear-input capability requirement. Retain both the view-header and full-screen landscape CSS rules in their additive conflict. Deliberate brief golden regeneration produces no changes.

Preserve the established migration layout: Postgres has contiguous migrations 0001 through 0036; SQLite has its existing 0020 baseline, incorporating the earlier schema, followed by contiguous migrations 0021 through 0036. Do not invent pre-baseline SQLite migrations.

Launch ceilings, automatic role placement, and current `atc hosts` windows use only the effective subscription for each machine and provider: the owner's manual assignment takes precedence over the latest detection. With neither, use only unattributed readings. Missing matching readings remain unknown. Historical subscriptions remain visible in Usage. The specifications state this rule before the implementation changes.

## Tests

Before the subscription fix, role-placement regressions fail for an old login above the ceiling, an old login with higher usage below the ceiling, and a manual assignment. Regression coverage also checks the current ceiling, lost detection, missing current readings, both providers, clearing an override, and preservation of historical windows.

Final validation runs after both additional merges, using Go 1.26.12 with a temporary HOME, the installed ShellCheck first on PATH, and disposable Postgres 16 storage in tmpfs. Detached runs retain logs and explicit exit codes outside the repository. All final checks pass:

- `make build`.
- `go test -race ./...` on SQLite and Postgres.
- `go test -v -tags browser ./internal/integration/browser/ -count=1` on SQLite and Postgres with a required headless browser, producing 616 screenshots per backend.
- `node --test web/app/*.test.js`: 296 passed, zero failures.
- `mise x golangci-lint@2.15.0 -- golangci-lint run`: zero issues.

Brief golden regeneration produces no changes. The subscription regressions and X12’s Work tests pass with the race detector on both backends. X12’s focused Linear, YouTrack, owner-blocker, and navigation tests pass on both backends. G17’s 16 landscape variants pass on both backends, covering Sessions and Work, native and fallback fullscreen, Details visibility, drawers, and safe-area padding. The known browser flakes do not reproduce and need no retry.

Post-commit `make hygiene` checks the complete tracked tree before delivery. Validation logs and screenshots remain outside the repository; the disposable database and task scratch files are removed.

## Not done

Live notification services and tracker accounts are outside fixture-based integration validation. The coordinator owns the pull request and release publication.
