# X69: plan stress with the slower of main's and this run's durations

PR #136's stress chunk 0 overran the 1320-second budget after 1257 s with no failed repetition. The plan estimated 1062 s from main's measured durations, but the PR had made those radar browser tests slower, and planning gave main's measurement precedence over this run's.

`loadDurations` now keeps, for each test, the larger of the two (`combineDurations`), so a change that slows a test plans with its own duration. A run can only make its own plan more conservative; the eight-chunk cap and the fail-closed budget are unchanged. Test: `TestPlanUsesTheSlowerOfMainAndThisRun`. Spec: deployment.md and CONTRIBUTING.md.
