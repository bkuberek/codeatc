# X31 Sign-in test transient state

Branch `test/x31-sign-in-transient`. Specs: [console API](../../docs/specs/console-api.md#subscriptions-and-provider-sign-in), [proposal 0008, Test layers](../../docs/proposals/0008-testing-and-ci.md#test-layers).

## Scope

Fix the console sign-in test that required the start response to contain the transient `starting` state. The fake machine can already have delivered its prompt when the response snapshot is built. Accept `starting` or a later non-terminal state, keep the method check, and preserve the condition wait for `waiting_for_code`.

The same test also required the code-submission response to contain `submitting`. Accept that state or a terminal outcome, retain the `needs_code` check, and keep the final successful-sign-in assertions. No product code changes.

## Decisions

Clarify the API spec first: start and code-submission responses contain the current login snapshot, which may have advanced before serialization. Review of the other console login tests and daemon login tests found no additional assertions of this pattern; daemon tests receive prompt and result events.

## Tests

The changed test passed on both SQLite and Postgres 16 in tmpfs with `ATC_TEST_REQUIRE_DATABASE=1` for Postgres:

```sh
scripts/stress.sh -c 0 -run '^TestASignInThroughTheConsoleSignsTheProviderIn$' ./internal/console/logins
```

Each backend passed 20 consecutive runs with `-race`, pinned to CPU 0 beside a busy loop. Go ran under a temporary HOME with the pinned Go toolchain and shared module and build caches.

`mise x golangci-lint@2.15.0 -- make lint` passed with zero issues. `node --test web/app/*.test.js` passed all 330 tests. `git diff --check` passed. `make hygiene` passed; it is also run after the commit before pushing.

## Not done

The full Go suite is left to CI as this task explicitly requires. No UI changes or browser tests.
