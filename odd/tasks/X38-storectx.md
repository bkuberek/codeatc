# X38 Fail fast on an outer write inside a transaction callback

Branch `fix/x38-store-callback-ctx`. Specs: data-model.md (Storage, "Write transactions").

## Scope

Since X35 every standalone SQLite mutation enters the store's writer admission. A write through the outer `Store` from inside one of its own `InTx` or `atomic` callbacks therefore waited forever for the admission its own callback held; before X35 it failed with `SQLITE_BUSY` after the busy timeout. No current code does this, but nothing caught it either, because callbacks captured the caller's context and the store could not tell it apart from any other.

This task passes a marked context into the callbacks and refuses such writes at once. It leaves `Tx.Try` unchanged (it runs inside a transaction that already owns admission). After the review, Postgres refuses such writes too (see Decisions).

## Cause

`txStarter.run` holds the one-slot writer channel for the whole transaction. A nested outer write reaches `serialized` (one statement) or `txStarter.run` again (a transaction) with the same store, finds the slot full, and blocks on it with no timeout. Replacing the new check with `false` through a Go overlay makes the new test hang in `serialized` until the test deadline, which proves the hang the review described.

## Change

- `txStarter.run` marks the context it passes to its callback with the transaction's admission: the store it belongs to, and a flag set when the transaction ends.
- `InTx` and `atomic` callbacks take that context as their first argument, `func(ctx context.Context, tx *Tx) error` and `func(ctx context.Context, q *Queries) error`. Naming the parameter `ctx` shadows the caller's context, so the body uses the marked one without further edits. About 170 callers across the store, the console modules and their tests change; callbacks whose outer context had another name (`r.Context()`, `f.ctx`, `t.Context()`) now use the callback's `ctx` inside.
- On SQLite, `serialized` and `txStarter.run` return `store.ErrOuterWrite` when the context carries a live mark of their own store, instead of waiting for the slot.

## Decisions

- **The mark names one store and ends with its transaction.** A context kept past the callback, or used for another store (database copy writes one store while reading another), writes as usual. Without the end flag, a callback's context kept by later work would refuse every write after the commit.
- **Both backends check the mark** (review fix). On Postgres an outer transaction with the callback's context waits for the events advisory lock the callback holds until `statement_timeout`, and an outer standalone write commits outside the transaction and survives its rollback. Refusing on both gives one contract, and the Postgres CI jobs catch misuse. A goroutine a callback starts with its context also gets `ErrOuterWrite` while the transaction is open; before, it waited and succeeded. No code does this; data-model.md says so.
- **Reads are unaffected.** They take no admission on either backend.

## Tests

- New `internal/store/outer_write_test.go`: an outer one-statement write, an outer `atomic` write and an outer `InTx` inside an `InTx` callback each fail with `ErrOuterWrite` while the transaction's own write commits; the callback's context still writes after its transaction and on another store.
- `go test -race` on SQLite and on Postgres (tmpfs container) passes for `internal/store`, `internal/console` and its `coordinators`, `messaging`, `metrics`, `notifications`, `requests` and `schedules` packages, and `internal/integration`.
- `scripts/stress.sh -c 0 -run` with the two new tests and the two admission contention tests whose callbacks changed: 80 runs passed under load with `-race`.
- The browser tests in the seven browser test files whose callbacks changed pass with the headless shell.
- `golangci-lint run` 2.15.0 reports 0 issues; `make hygiene` passes.

## Not done

`serialized` itself does not mark the context its own body uses; its bodies are single statements or row scans that never call back into the store.
