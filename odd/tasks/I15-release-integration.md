# I15 Release integration

Branch `release/v0.15.0`. Specs: notifications.md, work.md, roles.md, metrics.md, coordinators.md, terminal.md, session-discovery.md, console-api.md, data-model.md, security.md, and demo.md.

## Scope

Integrate additional notification channels, the GitLab tracker, role machine selection, subscription attribution, idle worker supervision, Codex turn-state detection, reviewed clear-input support, session project sectors, and refreshed demo fixtures. Each source branch retains its own merge commit in that order.

Pre-merge review covers account fingerprint and secret handling, idle-stop eligibility and grace, composer clearing, turn-state evidence, machine selection, notification destination validation and STARTTLS, and daemon-local GitLab credentials. A follow-up integration regression identifies historical subscription readings influencing current launch decisions.

## Decisions

Keep the existing UI omission regression alongside the new GitLab Settings tests. Combine the migration table expectations, retaining subscription tables and adding idle-worker watches. Combine the radar selection contract with the clear-input capability requirement. Deliberate brief golden regeneration produces no changes.

Preserve the established migration layout: Postgres has contiguous migrations 0001 through 0036; SQLite has its existing 0020 baseline, incorporating the earlier schema, followed by contiguous migrations 0021 through 0036. Do not invent pre-baseline SQLite migrations.

Launch ceilings, automatic role placement, and current `atc hosts` windows use only the effective subscription for each machine and provider: the owner's manual assignment takes precedence over the latest detection. With neither, use only unattributed readings. Missing matching readings remain unknown. Historical subscriptions remain visible in Usage. The specifications state this rule before the implementation changes.

## Tests

Before the subscription fix, role-placement regressions fail for an old login above the ceiling, an old login with higher usage below the ceiling, and a manual assignment. Regression coverage also checks the current ceiling, lost detection, missing current readings, both providers, clearing an override, and preservation of historical windows.

Validation uses Go 1.26.12 with a temporary HOME, the installed ShellCheck first on PATH, and disposable Postgres 16 storage in tmpfs. Long runs retain logs and explicit exit codes outside the repository. Brief golden tests pass without changing their files. The focused role-selection and current-subscription store tests pass with the race detector on SQLite and Postgres.

## Not done

Live notification services and tracker accounts are outside fixture-based integration validation. The coordinator owns the pull request and release publication.
