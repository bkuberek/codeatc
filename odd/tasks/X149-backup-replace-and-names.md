# X149 Safe backup replacement and source names

Branch `fix/x149-backup-replace-and-names`. Specs: data-model.md ("SQLite file"), deployment.md ("Teardown").

## Scope

Build each SQLite backup in a private temporary file and atomically publish it after completion. A failed same-day retry keeps the existing recovery point and cleans up the temporary file. Run retention only after publication.

Give each custom source filename a separate backup namespace and seven-copy history. Retention and purge use the same namespace matcher, so they preserve another source's backups and unrelated files. Postgres backup behavior stays an explicit no-op.

## Decisions

Use the SHA-256 digest of the complete source basename for custom backup names. This distinguishes filenames with and without extensions, bounds filename length, and avoids collisions with the default and pre-rename prefixes. Keep the documented default and pre-rename backup names and their shared retention history. Existing custom backups under the old default prefix cannot be attributed safely and are left for the owner to identify.

## Tests

The canceled-replacement, distinct-source retention and restore, and scoped-purge regressions fail against the unchanged implementation from `origin/main`, using a Go source overlay. All database files and purge targets are temporary directories. Whole-package `go test -race` passes for `internal/store`, `cmd/atc-tower`, and `internal/console` on SQLite and Postgres, including the Postgres backup no-op test. Postgres uses a disposable tmpfs container. `mise x golangci-lint@2.15.0 -- make lint` and `make hygiene` pass, including the private denylist. All three new regressions pass 20 repetitions each with `-race` on CPUs 0 and 1 beside two busy loops, using `scripts/stress.sh` with explicit test names. The purge fixture uses real empty SQLite databases and real backups, without unrelated schema migrations.

## Not done

No migration or automatic reassignment of old custom backups. No service manager or installed service is changed by these tests.
