# X50 Stress failures in the CI ledger

Branch `ci/x50-ledger-stress`. Spec: deployment.md ("CI failure ledger").

## Scope

Record failed stress tests from result JSONL using the existing per-test titles,
labels and open-issue deduplication. Dispatch and push runs always qualify. PR
runs exclude tests whose own lines changed, using an attempt-specific direct-change
plan published before explicit stress selections. Missing or malformed PR provenance
leaves a summary and skips stress records.

Main job failures without a failed test receive a job issue, deduped by job name
while open. The record identifies the job and run. Other branches retain summaries
for infrastructure failures.

## Decisions

Keep the privileged workflow checkout-free. Artifact content is bounded data passed
through files and jq; archive members are streamed, never extracted to their paths.
Reuse the existing issue cap, sanitization, output fencing and API-error handling.
Stress records include failed-round counts because their artifacts contain counts,
not the original test output. Direct-change provenance is separate from the final
selection so explicit selections do not conceal pre-existing failures.

## Tests

Package race tests cover testreport, stresscheck, changedtests and quarantine.
Workflow fixtures cover push and dispatch stress failures, changed and unchanged PR
tests, invalid provenance, main infrastructure failures and open-job deduplication.
The new process-based fixture tests run 20 consecutive times with the race detector
and two CPU loaders on macOS. Actionlint with ShellCheck, repository lint and hygiene
validate the workflows and tracked files.

## Not done

No live issue creation or PR creation; workflow behavior is exercised with a local
API fixture. No UI or database code changed.
