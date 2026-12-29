# X60 Preserve managed lane projects

Branch `fix/x60-lane-project`. Spec: session-discovery.md.

## Scope

Managed lanes retain the project selected at launch even when another project shares the repository. Discovery resolves projects only for observed sessions, and the applier refuses discovered project changes for managed sessions. Relaunch and its admission check use the stored launch project.

## Tests

A regression test reproduced a managed worker moving to a second project before the fix. The test supplies two projects sharing a repository. Package race tests, lint, hygiene and stress results are recorded with the task's validation artifacts.

Both new regression tests passed 20 stress runs with `-race` under CPU load. The relaunch regression also passed individually. Lint analysis passed with zero issues after its first run exceeded its analysis timeout. Hygiene passed before commit. Broad race runs reported process/relay failures and package timeouts in console, terminal, coordinators and integration; metrics passed on both backends, and console and discovery passed on Postgres. The web unit run hit its long-URL performance assertion under concurrent load. These validation failures require follow-up before merge; they are not claimed as passing.

Final terminal package reruns passed with `-race` on both SQLite and Postgres. Post-commit hygiene passed. The disposable Postgres container was stopped after validation.
