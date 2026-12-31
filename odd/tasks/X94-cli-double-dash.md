# X94: `--` does not end the flags in `atc send` and the other free-text commands

Branch `fix/x94-cli-double-dash`. Specs: messaging.md ("Sending").

## Scope

`parseInterspersed` (`cmd/atc/send.go`) parses the flags of every `atc` command that takes free text. `flag.FlagSet.Parse` consumes a lone `--` and returns the rest, but when the next word did not start with `-` the loop took it as a body word and called `Parse` again, which parsed the flags after the `--`.

## Cause

An agent that quotes a command after `--` could redirect its own message: `atc send --to owner -- I will run --to project:demo next` went to `project:demo` with the body `I will run next`. A negative number after `--` failed (`flag provided but not defined: -5`), and `atc progress --item bd-1 -- fixed the --state flag` was refused as an invalid state. The existing test covered only a first word that starts with a dash.

## Decisions

- The loop now checks whether the arguments a `Parse` call consumed end in the terminator, and when they do it returns the rest verbatim as the body.
- A `--` that is the value of a flag (`--to --`) is not the terminator: the helper looks at the flag before it and treats `--` as a value when that flag takes one.
- messaging.md says in "Sending" that flags may be interspersed and that a lone `--` ends them.

## Tests

- `cmd/atc/doubledash_test.go`: the three hunt proofs (send retargeting, a negative number, `progress --state` in the body) failed on `origin/main` and pass; `TestParseInterspersedDoubleDash` covers the terminator, boolean flags and `--` as a flag value.
- `go test -race ./cmd/atc/` passes. The tests use the package's fake `atcd` and no timing, so they need no stress run.

## Review fix

- `endedAtTerminator` looked only at the word before `--`, so `send --to --kind -- x --to b` still parsed the words after `--` as flags. It now walks the consumed words forward, skipping each non-bool flag and its value, and treats `--` as the terminator only when the walk reaches it as the last consumed word. `--to --kind --`, `--to -reply --` and `--to --to --` are in `TestParseInterspersedDoubleDash`.
- Decision: a lone `-` after `--` still reads standard input. messaging.md "Sending" now says so.
- The test FlagSet discards its usage output.
