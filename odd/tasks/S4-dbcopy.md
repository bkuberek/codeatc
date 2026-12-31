# S4 db copy keeps database passwords off the command line

Branch `fix/s4-db-copy-argv`. Specs: deployment.md ("The other commands", "Upgrading to phase B"), data-model.md ("Moving between backends").

## Scope

`atc-tower db copy --from URL --to URL` took both database URLs as flags. A Postgres URL usually holds its password, so the password sat in the process's command line for the whole copy, where every user of the machine can read it with `ps` or `/proc/<pid>/cmdline`. Built from `main`, a copy to an unreachable Postgres host showed its full URL, password included, in `ps -o args` while it waited to connect.

Each flag now names where its URL comes from:

- `secrets`: `ATC_TOWER_DATABASE_URL` in the console's secrets file, read with the rules of `serve` and without its environment fallback. This is the usual source for a move off the console's own Postgres database.
- `env:NAME`: the environment variable `NAME`.
- `-`: the first line of standard input, for a pipe from a password manager. Only one end may read it.
- The URL itself, when it holds no password: a SQLite URL, or a Postgres URL whose password comes from `PGPASSWORD` or `~/.pgpass`, which the Postgres driver reads.

An end that gives no URL (an unset variable, a secrets file `serve` would refuse or that lacks the key, an empty first line, `-` on both ends) exits 2 and names the flag and the variable, never a value. The secrets file is read after the old directories move, since it can come from the old configuration directory. The other ends are checked first, so a refused command line moves nothing.

`console.SecretsFilePath` now resolves the secrets file's path for both `serve` and `db copy`.

## Decisions

- **A password on the command line is deprecated, not refused.** A copy is a rare manual step, but scripts and the phase B upgrade notes used the old form. This release still copies such a URL after a warning on standard error that names the flag and the three other forms and says the next release refuses it. The same one-release fallback applies to environment secrets in `serve`. The warning covers a password in the user information, a `password` or `sslpassword` parameter, and any argument that is not a `sqlite:` or `postgres(ql)://` URL, such as a `key=value` connection string, whose password the command cannot rule out.
- **`env:NAME` and `-` instead of new flags.** A prefix keeps one flag per end. `env:` is not a database scheme, so no URL is mistaken for it.
- **No environment fallback for `secrets`.** `env:ATC_TOWER_DATABASE_URL` covers an install that still keeps the URL in its environment, without making `secrets` mean two things.

## Tests

- `go test -race ./cmd/atc-tower/ ./internal/console/` on SQLite, and `./cmd/atc-tower/` on Postgres 16: pass.
- New tests in `cmd/atc-tower/dburl_test.go`: a copy from the secrets file; a destination from standard input; each end that gives no URL exits 2 without the password in its message and without opening the destination; a URL with a password in its user information or a parameter, on either flag, or a `key=value` string, warns and names the flag, never the password; a URL without a password, or one from a variable, does not warn; the password check and the line reader on their own.
- `TestDBCopyToSQLiteStartsAConsole` now copies from `env:NAME` and makes its refused second copy read the source from standard input.
- `scripts/stress.sh -direct`: the changed tests, 20 runs each with `-race` on two loaded CPUs.
- `golangci-lint run`, `make hygiene`: clean.

## Not done

Refusing a password on the command line, in the next release.
