# X162 Dialog notice flood

Branch `fix/x162-dialog-notice-flood`. Specs: terminal.md ("First-run dialogs"), coordinators.md ("Dialogs at the start"), notifications.md ("Sources and attention"), data-model.md ("Settings", event catalog), console-api.md ("Settings"), worker-protocol.md ("Desired state"), session-discovery.md.

## Scope

Seven Claude Code workers of one project were relaunched on a worker machine right after the owner signed a new subscription in. Every one stopped before its first prompt at a dialog `atcd` did not recognize, and the owner got seven console notices in one minute, each asking to open a terminal, while the project's coordinator answered them within minutes.

The dialog was Claude Code 2.1.353's "Make auto mode your default permission mode?". It shows once per signed-in account, so a new subscription's account brings it back on every launch until it is answered. It starts on "Yes, set auto mode as my default permission mode", and its footer, "enter to confirm · esc to decline", was not one `tmux.StartDialog` knew.

This task:

- Recognizes the auto mode offer (`auto_mode`) and the Bypass Permissions warning (`bypass`) in `tmux.ReadFirstRun`, and the "esc to decline" footer in `tmux.StartDialog`.
- Has `atcd` answer both to match the permission mode the console gave the launch, while the new runtime setting `answer_first_run_dialogs` is on (the default). The offer gets "No, keep …", which keeps the launch's mode and never changes Claude Code's own default. The warning gets "Yes, I accept" for a `bypassPermissions` launch and "No, exit" for any other. Both use the trust dialog's key guards. With the setting off, the dialog is reported with the new cause `answers_off`.
- Sends a dialog notice to the coordinator that launched the worker at once, and to the owner only when the dialog stays past `dialog_owner_grace_minutes` (default 5, 0 for at once), or at once when no coordinator was told. Owner notices of one machine and project that fall due within a minute go as one notice listing the sessions.
- Adds both settings to Settings → Console.

## Decisions

- **Owner's decision.** The console is the one place these choices are made, and `atcd` answers the dialogs to match it. One switch covers the auto mode offer and the bypass warning. The trust dialog keeps its per-project setting. Coordinators get no new per-dialog handling.
- **No migration.** Both settings are runtime settings in `console_settings`. What the console told about a session's dialog lives in the session's `launch_spec` under `dialog_notice`, as `opening_prompt` does. The column is JSON, and `atcd` never reads that key.
- **Batching.** A due owner notice waits one minute (`DialogBatchWindow`) after the first one of its machine and project fell due. Everything of that group due by then goes in the same notice. The expiry sweep, every 5 seconds, sends it. A session that got past its dialog, ended, or moved to another generation is settled and the owner is not told.
- **A declined bypass warning** ends Claude Code ("No, exit"). For a launch not in `bypassPermissions` this is what the owner asked for, and the launch fails like any process that exits at its start.
- **Compatibility.** A console older than the new dialog values refuses that one event and logs it. It still tells about the dialog from discovery's `awaiting_dialog`.
- **Combination with X145 (PR #247).** That PR rewrites the trust dialog's path rows (`FirstRun.rows`, `PathRows`) and passes a context to `namesOwnDirectory`. This task adds `FirstRun.Keep`, a two-choice reader (`readChoices`) and a branch before the trust footer. The changes touch different code. Merging them conflicts in one line of the watch (`case d.Kind == tmux.DialogTrust && !namesOwnDirectory(ctx, item, ws, d)`) and in the neighbouring field comments of `FirstRun`.

## Evidence

- The bypass warning was captured from Claude Code 2.1.353 in a disposable tmux server under a temporary home, at 160 and 60 columns (`internal/tmux/testdata/first-run/claude-2.1.353-bypass*.ansi`).
- The auto mode offer is shown only to a signed-in account that has not seen it, so it cannot be captured on demand. Its fixture (`claude-2.1.353-automode.txt`) is the screen an earlier capture printed with its blank rows removed, with those rows put back in the layout the bypass warning uses. The reader accepts the screen either way.

## Tests

- On the base, the auto mode screen is not a start dialog. Three workers of a live coordinator that report a dialog give the owner three notices at once.
- `go test -race` of `internal/tmux`, `internal/protocol`, `internal/store`, `internal/console`, `internal/console/coordinators`, `internal/console/terminal`, `internal/daemon/terminal`, `internal/discovery` and `internal/integration` on SQLite.
- `node --test web/app/*.test.js`.
- Browser: `TestTheFirstRunDialogSettingsSaveFromSettings`, plus the other settings and unread-badge browser tests.
- `make stress` for the new `internal/daemon/terminal` tests, which drive a fake Claude Code in real tmux.
- `golangci-lint` 2.15.0 and `make hygiene`.

## Not done

- `atcd`'s watch ends once Claude Code's prompt has shown for 5 seconds. A dialog drawn after that is not answered, and discovery and the console still report it as before.
- The coordinator's notice text for the new dialogs is the generic "read it and tell the owner", which applies only when the setting is off or an answer did not take.
