# X96 Jira cap order

Branch `fix/x96-jira-cap-order`. Specs: work.md ("The work item", "Jira").

## Scope

The Jira reader read open and recently resolved issues with one query ordered by key and stopped at 500 issues. In a project with many recently resolved issues, the 500 lowest keys were closed ones and the newest open issues (the highest keys) were dropped, which hides ready work from the Work view and the coordinator. work.md already says a capped tracker keeps every open item first, then the most recently closed.

The reader now reads in two passes that share the 500-item budget: open issues first, then issues resolved in the last 14 days, newest resolution first. Cloud and Data Center both use it.

## Decisions

- When the open pass fills the budget, the closed pass runs as a one-issue probe so `dropped` still reports closed issues that were left out. Cloud reports `dropped = 1` with `dropped_lower_bound = true`; Data Center reports the closed `total`.
- Cloud skips the probe when the open pass already reported a lower bound, since it cannot raise it.
- An issue that changes state between the two queries is kept once. A page that holds only duplicates within one pass still fails the read.
- The existing fakes in the package answered every query alike; they now answer the closed query separately.

## Tests

- `cap_order_test.go`: open issues are kept first at the cap on both deployments (closed fill the rest, open exactly at the cap, open over the cap, everything fits), the two JQL texts, and the dropped counts. It fails on the old reader.
- `go test -race ./internal/daemon/work/...` passes.

## Not done

Nothing. The reader tests use local TLS fakes only, with no timers or processes.

## Review fix

- The test fixture now gives the closed issues the low keys (PRJ-1..500 resolved, PRJ-501 open, as in the hunt) and the open issues the high keys, and the fake answers a combined `open OR resolved` query in key order. The tests now fail on the old reader because the open issue is missing, not because the fake ignored the JQL. The misleading comment and a dead branch in the test are gone.
- The closed pass now orders by `resolved DESC, key DESC`. Issues resolved in the same second have no defined order otherwise, and Data Center pages by `startAt`, so a page could repeat or skip issues. The key makes the order unique. `work.md` and the test assertion carry the same text.
- Known and accepted: an issue that changes state between the two passes within one poll may be missing or counted once more in `dropped` for that snapshot; the next poll corrects it.
