# E2 Linear tracker

Branch `feat/linear-tracker`. Specs: [work.md](../../docs/specs/work.md#linear) and [proposal 0003](../../docs/proposals/0003-trackers-and-work.md#linear).

## Scope

Add the read-only Linear tracker on the tracker machine, using the shared API-tracker credential loader and HTTPS client. Add team and optional project selection, a machine-local key-file path, state mapping, the Linear coordinator brief, and issue validation with lowercase `lab/eng-123` branches. Reuse E1's shared migration 0031, `APIReader` adapter, and checkout-optional API relay targeting; this task adds no migration.

## Decisions

Map workflow types rather than team-specific state names, with review-name detection for started states and owner overrides by normalized name. Only incoming `blocks` relations block the issue. Include each source issue's state so an open blocker outside the selected project or item cap still prevents readiness. Refuse truncated relation connections instead of claiming uncertain work is ready.

Read open issues before recently completed or canceled issues, in bounded pages with cursor checks and a 500-item cap. Report a lower bound when additional items are omitted. Descriptions appear only in detail. Normalize and bound every field before it reaches the relay.

Use only compiled queries, raw personal-key authorization, and a credential file bound to the exact Linear endpoint. Reload the shared private TOML credential for every request. Keep API errors generic and back off list and detail together after a rate limit. Periodic relay reads use 60 seconds; refresh keeps the common throttle. Tracker construction makes no API call.

The brief includes the configured project UUID so a coordinator cannot accidentally select work from the rest of the team. The coordinator claims and completes issues through its own Linear tools. The daemon never writes an issue or supplies its key to an agent. The brief requires completion after merge, and supervised launches still wait for owner approval.

## Tests

Invented GraphQL response fixtures cover workflow types, review names, metadata, priorities, relation direction, blockers outside the snapshot, detail scope, pagination, the item cap, and project filters. Injected HTTP responses cover raw authorization, partial GraphQL errors, response bounds, redirects, rate limits, and sanitized failures. Adapter tests cover lazy reads, credential rotation, mode and kind refusals, and valid relay frames.

A fake-team coordinator cycle exercises the real supervised launch and owner-approval routes, verifies the issue identifier survives approval and the default branch is `lab/eng-1`, and reads completion back from the fake team. No test uses a real Linear account or external service. The supervised brief has a golden fixture.

Browser tests at desktop and phone sizes save and reload Linear settings, check horizontal overflow, and capture screenshots when requested. Validation:

- `go test -p 2 ./...`: all code packages pass; only the pre-declared local `TestInstallScriptShellcheck` failure remains because the shellcheck shim is unavailable.
- `go test -tags browser ./internal/integration/browser/`: the full browser suite passes.
- `node --test web/app/*.test.js`: 287 tests pass.
- Targeted race tests pass after adopting the shared API adapter, including the checkout-free read, project-scoped brief, private credential reload, and supervised coordinator cycle.
- Lint passes before shared base `c1b5c206`. That base adds four inherited findings: one unused test parameter and three De Morgan simplifications in the shared API checkout checks. No Linear-specific finding remains.
- `make hygiene` passes with the configured private denylist after committing.

## Not done

A live Linear-account cycle is intentionally excluded: the acceptance exercise uses an invented local team and the real owner-approval boundary. Initial long-running test commands hit the command runner's limit; detached runs recorded the complete results above. The shared lint corrections are supplied by the shared tracker task.
