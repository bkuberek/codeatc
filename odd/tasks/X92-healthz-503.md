# X92 /healthz answers 503 for any database failure

Branch `fix/x92-healthz-503`. Specs: console-api.md ("Conventions"), deployment.md ("Health").

## Scope

`GET /healthz` returned the raw `Ping` error, which the refusal mapping turned into `503` only for errors the store lists as unavailable. A closed pool (`sql: database is closed`), a SQLite I/O or path error and a Postgres authentication failure answered `500 internal`, although the specs promise `503` whenever the database does not answer. `healthz` now answers `503 unavailable` (with `Retry-After`) for any `Ping` error, logs the error, and never returns its text.

The specs also called `/healthz` "the one route with no gate" while security.md applies the Host check to it. console-api.md and deployment.md now say it takes no credential and no session, and that the Host check still applies, which is what the code does.

## Decisions

- Any `Ping` error is `unavailable`, not only the store's list: a supervisor asks whether the console can serve, and every failed ping means it cannot.

## Tests

- `TestHealthzAnswers503ForAnyDatabaseFailure` (`internal/console`): a closed store answers `503` with the JSON envelope, code `unavailable`, `Retry-After`, no error text, and a log line. It failed before the fix with `500 internal`.
- `TestHealthzAnswersWithoutCredentials` still covers the 200 case.

## Not done

An unreachable Postgres address and a bad credential are not tested separately: both reach the same branch as the closed pool, which the test covers on either backend.
