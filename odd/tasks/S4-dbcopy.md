# S4 db copy keeps database passwords off the command line

Branch `fix/s4-db-copy-argv`. Specs: deployment.md ("The other commands", "Upgrading to phase B"), data-model.md ("Moving between backends").

## Scope

`atc-tower db copy --from URL --to URL` took both database URLs as flags. A Postgres URL usually holds its password, so the password sat in the process's command line for the whole copy, where every user of the machine can read it with `ps` or `/proc/<pid>/cmdline`. Built from `main`, a copy to an unreachable Postgres host showed its full URL, password included, in `ps -o args` while it waited to connect.

Each flag now names where its URL comes from:

- `secrets`: `ATC_TOWER_DATABASE_URL` in the console's secrets file, read with the rules of `serve` and without its environment fallback. This is the usual source for a move off the console's own Postgres database.
- `env:NAME`: the environment variable `NAME`.
- `-`: the first line of standard input, for a pipe from a password manager: at most 64 KiB with its line ending, which is dropped (LF or CRLF). Only one end may read it.
- The URL itself, when it holds no password: a SQLite URL, or a Postgres URL whose password comes from `PGPASSWORD` or `~/.pgpass`, which the Postgres driver reads.

A URL on the command line that holds a password, and any other value that is not a `sqlite:` or `postgres(ql)://` URL, is refused with exit 2 before anything moves or opens. The message names the flag and the four forms, never the value.

An end that gives no URL (an unset variable, a secrets file `serve` would refuse or that lacks the key, an empty or overlong first line, `-` on both ends) exits 2 and names the flag and the variable, never a value. So do `--from` and `--to` with the same value. The secrets file is read after the old directories move, since it can come from the old configuration directory. The other ends are checked first, so a refused command line moves nothing.

`console.SecretsFilePath` now resolves the secrets file's path for both `serve` and `db copy`.

## Decisions

- **A password on the command line is refused, not deprecated.** By the time a warning prints, the password is already in the process list, and it stays there for the whole copy; a refusal ends the process in milliseconds and shows the safe forms when they are needed. `db copy` is a manual, one-shot command run with the console stopped, so nothing unattended breaks, unlike `serve`'s one-release environment fallback. The check covers a password in the user information (an empty one included), a `password` or `sslpassword` parameter, and any value that is not a `sqlite:` or `postgres(ql)://` URL, such as a `key=value` connection string, whose password the command cannot rule out, or a mistyped form such as `secret` or `ENV:NAME`.
- **`env:NAME` and `-` instead of new flags.** A prefix keeps one flag per end. `env:` is not a database scheme, so no URL is mistaken for it.
- **No environment fallback for `secrets`.** `env:ATC_TOWER_DATABASE_URL` covers an install that still keeps the URL in its environment, without making `secrets` mean two things.

## Tests

- `go test -race ./cmd/atc-tower/ ./internal/console/` on SQLite and on Postgres 16: pass.
- `cmd/atc-tower/dburl_test.go`: a copy from the secrets file; a destination from standard input; each end that gives no URL exits 2 with its whole message, without the password and without opening the destination; a URL with a password in its user information or a parameter, on either flag, a `key=value` string, and the mistyped forms `secret`, `ENV:NAME` and `env` exit 2 with the refusal that names the flag, never the password, with nothing moved and neither end opened; a URL without a password, or one from a variable, is accepted; the same end twice exits 2; the password check and the line reader on their own.
- `TestNothingMovesBeforeACommandStartsItsWork` covers a password on the command line, a mistyped form and the same end twice.
- `TestDBCopyToSQLiteStartsAConsole` copies from `env:NAME` and makes its refused second copy read the source from standard input.
- `scripts/stress.sh -direct`: the changed tests, 20 runs each with `-race` on two loaded CPUs.
- `golangci-lint run`, `make hygiene`: clean.

## Review fixes

A review of the first change asked for these, and each is above:

- MUST: refuse a password on the command line now, with exit 2 before the old directories move, instead of copying after a warning. The warning test became a refusal test.
- SHOULD: a mistyped form (`--from secret`, `ENV:NAME`) exits 2 instead of failing to connect with exit 1; the refusal covers it.
- SHOULD: the missing-secrets-file case asserts the whole message, and so does every other case of `TestDBCopyRefusesAnEndWithoutAURL`.
- Nits: the spec gives the 64 KiB limit of standard input and the dropped CRLF; `--from` and `--to` with the same value exit 2.
