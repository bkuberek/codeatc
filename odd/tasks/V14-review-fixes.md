# V14 Review fixes

Branch `fix/v14-review`. Specs: [work.md](../../docs/specs/work.md), Jira, API readers, snapshot limits, and omission notices; [data-model.md](../../docs/specs/data-model.md), work summary metadata.

## Scope

Preserve Jira pagination omissions in snapshots on Cloud and Data Center. Restore the review regression and distinguish exactly 500 eligible issues from 501 or more.

The Work view now describes omitted or unscanned items without guessing their state, names each reader’s budget, and distinguishes exact counts from lower bounds. Linear and YouTrack mark their conservative counts. The flag reaches the stream, connection test, and stored summaries. The browser regression uses the production GitHub reader with 501 open issues.

## Decisions

Cloud reports a lower bound of one when the retained final page has a next cursor. Data Center reports its remaining total. Pagination metadata belongs to each read, avoiding shared mutable state between List and Snapshot. The optional `dropped_lower_bound` flag survives API adaptation and additional relay size truncation.

## Tests

Targeted Jira and work relay tests cover both deployments, exact and lower-bound counts, exactly 500 issues, 501 issues, larger totals, and API metadata preservation through relay framing.
