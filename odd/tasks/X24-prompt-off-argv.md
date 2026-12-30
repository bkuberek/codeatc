# X24 Keep launch briefs off command lines

Branch `fix/x24-prompt-off-argv`. Spec: terminal.md ("Launch command").

## Scope

Every nonempty opening prompt for Claude Code and Codex now uses the existing private launch file, including resumed conversations. The command line carries only an instruction to read that file. Previously prompts up to 8 KiB appeared verbatim in process arguments, exposing briefs and making process-pattern cleanup match unrelated agents.

## Decisions

Reuse the established file delivery mechanism for all prompt sizes. Empty prompts retain their existing behavior. Files have mode 0600 inside a launch directory created with mode 0700.

## Tests

A short-prompt regression failed before the fix: the brief was the final argument and no prompt file existed. Regression coverage exercises both providers with short, long, and flag-like prompts, verifies file contents and permissions, and checks the final argument. Existing launch and resume assertions now expect file instructions.

Targeted `go test -race` passed for prompt-file regression and folder argv assertions. `make lint` passed with zero issues; `make hygiene` passed with the private denylist. Whole-package race runs were attempted: checkouts, files, schedules, console terminal and work passed; daemon terminal, integration and coordinators reported failures or ten-minute timeouts. The daemon terminal runs included failures in unchanged read-only-root and old-server capture tests. The loaded 20-run stress gate was started; observed prompt, resume and folder cases passed, but the run was stopped at the coordinator's request so Linux can complete validation. No store or UI change requires a backend or browser-specific run.

## Not done

The coordinator will complete the stress gate and full affected package checks on Linux. Local macOS validation does not establish a passing full package or 20-run gate.
