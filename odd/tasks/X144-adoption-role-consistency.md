# X144 Coordinator adoption role consistency

Branch `fix/x144-adoption-role-consistency`. Spec: coordinators.md, "Coordinator sessions / Adopt".

## Scope

Coordinator adoption accepts only worker or driven sessions. A session holding a standing or on-demand role must be released from that role first, preserving a single role per session and the standing role's lane ownership. The shared eligibility check rereads the session role and project autonomy in the write transaction, refusing adoption if the project changed to manual or the session took another role after the initial check.

The existing request for the project's current live coordinator remains idempotent, including when an overlapping adoption commits between the initial read and the transaction. The transaction returns without sending another brief; the manual-level refusal retains precedence.

## Tests

All three regression tests failed against the unchanged product code from the main branch before the fix: standing-role adoption, a project changing to manual between checks, and a session taking a standing role between checks. The latter two use synchronous query hooks rather than sleeps or scheduler timing.

- `go test -race ./internal/console/coordinators` passed on SQLite and Postgres.
- `scripts/stress.sh -run 'Test(CoordinatorAdoptionMustReleaseStandingRoleFirst|AdoptionMustRecheck)' ./internal/console/coordinators` passed on both backends: 20 repetitions of each of the three regressions, with the race detector on two CPUs beside CPU loaders.
- `mise x golangci-lint@2.15.0 -- make lint` passed.
- `make hygiene` passed with the private denylist.

No UI or migrations changed.

## Review regression

`TestSameLaneOverlappingAdoptionsAreIdempotent` reproduces overlapping requests with a synchronous one-shot query hook. It failed before the review fix with a 400 telling the owner to release the current coordinator. It checks that both requests succeed, the lane remains the live adopted coordinator, and only the committing request sends a brief.

The new regression passed 20 repetitions with `-race` under CPU load on SQLite and Postgres 16 with tmpfs storage. Lint passed with concurrent runners allowed after the initial lint invocation encountered another runner's lock.
