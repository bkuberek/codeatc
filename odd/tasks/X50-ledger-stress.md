# X50 Stress failures in the CI ledger

Branch `ci/x50-ledger-stress`. Spec: deployment.md ("CI failure ledger").

## Scope

Record failed stress tests from result JSONL using the existing per-test titles,
labels and open-issue deduplication. Dispatch runs qualify; main pushes do not run
stress. PR runs exclude tests whose own lines changed, using the newest available
direct-change plan at or before the current attempt, published before explicit
stress selections. Missing or malformed PR provenance leaves a summary and skips
stress records.

Main job failures without a failed test receive a job issue, deduped by job name
while open. Aggregate jobs only report their needs and are excluded explicitly.
Carried-over failures and missing current-attempt test artifacts record nothing.
Cancelled jobs and runs record nothing. The record identifies the job, conclusion,
run and attempt. Other branches retain summaries for infrastructure failures.

## Decisions

Keep the privileged workflow checkout-free. Artifact content is bounded data passed
through files and jq; archive members are streamed, never extracted to their paths.
Reuse the existing issue cap, sanitization, output fencing and API-error handling.
Stress records include failed-round counts because their artifacts contain counts,
not the original test output. Direct-change provenance is separate from the final
selection so explicit selections do not conceal pre-existing failures in the
normal workflow. Provenance is advisory: PR code can hide its own stress flakes or
forge records, bounded by the unchanged cap of 20 issues per run.

## Tests

Package race tests cover testreport, stresscheck, changedtests and quarantine.
Workflow fixtures cover dispatch stress failures, changed and unchanged PR tests,
invalid or missing provenance, reruns reusing the newest eligible selection, main
infrastructure failures and open-job deduplication. Fixtures also cover aggregate
failures alongside test failures, carried-over attempts and start times, cancelled
jobs and runs, hostile stress names and oversized lines, traversal rejection and
root-package deduplication.
The new process-based fixture tests run 20 consecutive times with the race detector
and two CPU loaders on macOS. Actionlint with ShellCheck, repository lint and hygiene
validate the workflows and tracked files.

## Not done

No live issue creation or PR creation; workflow behavior is exercised with a local
API fixture. No UI or database code changed.
