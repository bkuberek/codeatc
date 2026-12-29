# X62 Background-agent permission dialog detection

Branch `fix/x62-dialog-detection`. Spec: session-discovery.md, “Visible prompt fallback”.

The captured Claude Code Monitor dialog was rejected by two independent footer checks: the background-agent stop hint was unknown, and the final horizontal rule contained a session label. Discovery now accepts that exact hint and a labeled horizontal rule only at the end of the screen. The numbered choices, question, and active-input checks remain required.

A redacted captured fixture preserves the command block and separators. A regression test recognizes it and rejects it when followed by a composer, transcript view, or ordinary output. This test is a pure parser test; it starts no processes and uses no timers or concurrency.

The console needs no change: `waitingOnInput` accepts `waiting_for_input` for any reason. Existing `TestCoordinatorReadsAndAnswersItsWorkers` covers a worker with `awaiting_permission`, screen reading, and answering.

Validation results are retained privately under the task's artifact directory.

The new pure parser regression passed 20 repetitions with `-race`; its initial run failed against the previous parser. Lint passed with zero issues after a package-loading timeout retry. Hygiene passed with the configured private denylist. The broad tmux/discovery/daemon/console run encountered process deadlines and ten-minute package timeouts; a clean affected-package run and Postgres coordinator run are recorded separately. No browser or web code changed.
