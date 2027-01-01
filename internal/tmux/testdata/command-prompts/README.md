# Command prompt fixtures

The original fixtures derive from real styled `tmux capture-pane -e` output, retaining the input region and footer as `atc screen` would lay them out. The conversation is omitted. User metadata and other words are replaced with `example`; the ANSI styling and structural boundaries are preserved.

- `claude-2.1.353-empty.ansi`: Claude Code 2.1.353 during a busy turn, with a spinner, an empty `❯` input between rules, a session name in the upper rule, and a custom status and permission-mode footer below the lower rule. The spinner makes this a running turn even without an interrupt footer; guarded command and clear paths refuse it.
- `codex-0.172.0-empty.ansi`: Codex CLI 0.172.0 at an empty `›` composer, with a dim placeholder, a metadata line and the `← for agents · ? for shortcuts` footer, without a lower rule.

The variants in `TestSyntheticCommandPromptStatusLayouts` are explicitly synthetic. No real background-shell, monitor, or queued-message captures were available for those variants. Those variants verify that text outside a known input boundary is allowed and that unknown or nonempty input remains refused; they do not claim capture-backed support for a mode's actual layout.

## Round-two Claude Code captures

The following fixtures retain the bottom twenty lines of Claude Code 2.1.353 `tmux capture-pane -p -e` output from a disposable server with a temporary home and invented names:

- `claude-2.1.353-default-idle-empty.ansi`: default idle input with a dim hint, without an inverse cursor cell.
- `claude-2.1.353-default-typed-command.ansi`: `/compact test` typed but not submitted, without an inverse cursor cell.
- `claude-2.1.353-vim-insert-empty.ansi`: empty vim INSERT input; the footer contains `-- INSERT --`.
- `claude-2.1.353-vim-normal-empty.ansi`: empty vim NORMAL input, with no mode indicator. Its input cannot be distinguished from default idle before typing.
- `claude-2.1.353-vim-normal-history-search.ansi`: typing `/compact test` in NORMAL opens Search prompts and puts the text in its search field.
- `claude-2.1.353-default-busy-empty.ansi`: a running turn with empty input and the `esc to interrupt` footer.

The two cursor fixtures are **derived from real captures, cursor bytes as quoted by the reviewer**. The supplied cursor files were blank; only the prompt line of the corresponding non-cursor capture was replaced:

- `claude-2.1.353-default-idle-cursor.ansi`: `❯` plus a nonbreaking-space separator, then SGR 7, one space, and SGR 0; no hint.
- `claude-2.1.353-default-typed-cursor.ansi`: `❯` plus a nonbreaking-space separator, `/compact test`, SGR 7, one space, and SGR 0.

`claude-2.1.353-derived-idle-sauteed.ansi` is **derived** from `claude-2.1.353-real-idle-after-turn.ansi`: its one blank row two rows above the upper rule holds a finished line, `✻ Sautéed for 40s · done 8:45 PM`, styled as the real finished lines of `claude-2.1.353-real-dialog-bash.ansi` (SGR `38;5;248`). Claude Code 2.1.353 picks its finished verb at random from a list its binary holds (Baked, Brewed, Churned, Cogitated, Cooked, Crunched and Sautéed among them), and an ASCII-only verb read `Sautéed` as a spinner (X165). The tests derive a combining-accent form, another accented verb and an accented running spinner from it.

Additional mutations in tests are synthetic, including a cursor in the middle of input, overlay cleanup retaining a draft, and a running turn racing the post-typing check. The tests do not infer vim NORMAL from the absence of an INSERT indicator: they reject the resulting history-search layout before Enter.

## Round-three live captures

The four `claude-2.1.353-real-*.txt` fixtures are byte-for-byte styled captures supplied by a reviewer driving the production sender through a tmux observer against Claude Code 2.1.353 on macOS, in disposable sessions with invented names:

- `real-b-dialog.before`: idle input after an in-session dialog, including the inverse-space cursor.
- `real-k-draft.before`: an unsent draft with that cursor.
- `real-d-normal-dialog.after`: vim NORMAL inline search with a `no matching prompt:` footer below the prompt's lower rule.
- `real-g-nd-hist.after`: inline search still active with a `search prompts:` footer after Ctrl-U cleared the query.

Tests also mutate these captures to put an exact matching command or a stale history entry in the input while search remains active. Those mutations and the delayed redraw sequences are synthetic. They verify that input equality never overrides search state, that Escape alone leaves search, and that conversation text mentioning the interrupt hint is not treated as a running-turn footer.

## Release review reconstructions

The `review-*.ansi` fixtures reconstruct the reviewer's described Claude Code 2.1.353 and Codex 0.179.0 screens. They are synthetic descriptions of observed mid-cursor and multiline drafts, Claude's spinner with queued input and no interrupt hint, Codex's queue-message footer, and a full search overlay that hides idle evidence. They are not byte-for-byte captures. Cursor styling follows the earlier supplied captures. Transition sequences and failure injections in tests are synthetic.

## Round-three Linux checks

The `live-*.ansi` files are styled `tmux capture-pane -e -p` captures from disposable tmux sessions with temporary provider homes, dummy keys, and a loopback-only Claude endpoint. Temporary paths are replaced with `/tmp/example`. Claude Code was 2.1.353; the installed Codex was 0.172.0, so these captures do not claim verification of 0.179.0.

- `live-claude-model.ansi`: model selection; ClearInput refused without keys and the screen stayed unchanged.
- `live-claude-first-line.ansi`: two-line draft with the cursor on the first line; ClearInput cleared both lines and retained their newline in its preview. `live-claude-cleared.ansi` is the resulting screen.
- `live-claude-retry-queued.ansi`: connection retry without an ellipsis or interrupt footer, with a queued draft and an update notice above the input box; ClearInput refused without keys.
- `live-codex-trust.ansi`: first-run folder trust; ClearInput refused without keys and the screen stayed unchanged.
- `live-codex-first-line-hidden-footer.ansi`: multiline draft with the cursor on line one; this version hides its known idle footer, so ClearInput refused without keys.

A temporary Go harness called the production `tmux.ClearInput` with capture and key callbacks against the disposable server. The harness and server were removed after verification.

## X21 wrapped-composer captures

Styled `tmux capture-pane -p -e` captures of Claude Code 2.1.353, signed in, in a disposable tmux server and a scratch directory, with a fresh empty session. Status lines that named other sessions and the scratch path are replaced with `example`; the input region and its styling are unchanged.

- `claude-2.1.353-real-wrapped-command.ansi`: at 200 columns, `/compact` with 242 characters of instructions (quotes, a tilde, commas, parentheses, a period), word-wrapped onto two rows: the first after `❯` and a nonbreaking space, the second with a two-space indent; the space at the break is gone.
- `claude-2.1.353-real-wrapped-after-ctrl-u.ansi`: the same input after one Ctrl-U, which removed only the second row and left the first 189 characters of the command.
- `claude-2.1.353-real-scrolled-command.ansi`: at 60 columns, about 1000 characters typed in 256-byte chunks: the composer shows its last 18 rows under a `↑ 1 more` upper rule, and the `❯` row is out of view.

## X21 Codex captures

Styled captures of Codex CLI 0.172.0 panes, supplied from live sessions; the working directory and the session title in the metadata line are replaced with `~/example/repo` and `example`, and only the rows from the popup or the last turn down are kept.

- `codex-0.172.0-real-idle-placeholder.ansi`: an idle session with a background terminal running: the `›` composer shows only the dim `Ask Codex to do anything` placeholder above the metadata line and the `← for agents · ? for shortcuts` footer. It reads as an empty prompt.
- `codex-0.172.0-real-slash-popup.ansi`: the same layout after typing `/`: the slash-command popup above the composer, its highlighted `› /model` row in inverse video, the composer row `› /`, and no footer.

## X23 Codex popup captures

Styled `tmux capture-pane -p -e` captures of a live Codex CLI 0.172.0 session in a 200x50 pane, taken step by step after `atc command --when-idle` refused `/compact` there: idle, after `/`, after `/compact`, and after a manual Enter, which showed `Compacting context`. They replace the earlier derived `/compact` popup, which assumed a blank row above the popup. The working directory and the session title are replaced with `~/example/repo` and `example`, the conversation rows kept above the popup are reworded to neutral text with their styling unchanged, and only the bottom rows are kept.

- `codex-0.172.0-real-compact-popup-under-output.ansi`: after `/compact` was typed: the highlighted `› /compact` row (SGR `0;1;7`) sits directly under the dim `Worked for …` line that ended the last turn, with no blank row between, then one blank row, the composer `› /compact`, a blank row and the metadata line, and no footer.
- `codex-0.172.0-real-slash-popup-under-output.ansi`: after `/` alone: eight popup rows with `› /model` highlighted, the top one directly under a dim line of command output, then one blank row, the composer `› /`, a blank row and the metadata line.

## X29 prompt suggestion captures

Styled `tmux capture-pane -e -p` captures of Claude Code 2.1.353 in a disposable server and scratch directory, after a trivial tool-free turn with prompt suggestions enabled. Only the bottom input frame and idle footer are retained; account information, session metadata, and paths are omitted. The suggestion concerns an invented example app.

- `claude-2.1.353-real-prompt-suggestion.ansi`: the predicted next prompt after `❯` and its nonbreaking-space separator; SGR `2` enables dim text and SGR `0` resets it.
- `claude-2.1.353-real-suggestion-typed-draft.ansi`: the same composer after literal draft text was typed. The suggestion disappears and the draft has no dim attribute.

The tests derive mixed draft/suggestion and unstyled cases from these captures and label them as derived. The existing `codex-0.172.0-real-idle-placeholder.ansi` provides the real Codex hint contrast. An unstyled suggestion remains input: its wording cannot distinguish it from a draft. These captures confirm the existing styled reader's behavior; they do not establish the cause of the reported field blockage.

## X59 session state captures

Styled `tmux capture-pane -p -e` captures of Codex CLI 0.172.0 and Claude Code 2.1.353 on Linux, each in a disposable tmux server with a temporary home (and `CODEX_HOME`), a dummy key, and a loopback-only fake model endpoint. The endpoint held a response stream open to keep a turn running, or returned a scripted tool call to raise a permission dialog. The scratch working directory is replaced with `/tmp/example`; in the narrow captures, its wrapped and truncated fragments are replaced with `example`. Panes were 120 columns unless named narrow.

- `codex-0.172.0-real-busy-empty.ansi`: a running turn with `• Working (6s • esc to interrupt)` above an empty composer whose footer still reads `← for agents · ? for shortcuts`.
- `codex-0.172.0-real-busy-draft.ansi`: the same turn with a typed draft; the footer reads `tab to queue message`.
- `codex-0.172.0-real-busy-command.ansi`: a turn running a command, with `◦ Working (8s • esc to interrupt) · 1 background terminal running …`.
- `codex-0.172.0-real-busy-narrow.ansi`: a running turn in a 24-column pane, where the status reads `◦ Working (5s • esc to …`.
- `codex-0.172.0-real-idle-after-turn.ansi`: idle after a finished turn (`• Done.`, `Worked for <1s • …`).
- `codex-0.172.0-real-dialog-command.ansi`: `Would you like to run the following command?` with numbered choices and `Press enter to confirm or esc to cancel`.
- `codex-0.172.0-real-dialog-edits.ansi`: `Would you like to make the following edits?` for a patch the model ran through `exec_command`.
- `claude-2.1.353-real-dialog-create.ansi`, `claude-2.1.353-real-dialog-edit.ansi`, `claude-2.1.353-real-dialog-bash.ansi`: `Do you want to create notes.md?`, `Do you want to make this edit to main.go?`, and `Do you want to proceed?`, each above `tab to amend · esc to cancel`.
- `claude-2.1.353-real-dialog-bash-narrow.ansi`: the Bash dialog in a 60-column pane, where two choices wrap onto deeper-indented rows.
- `claude-2.1.353-real-busy-tip.ansi`: a running turn with a `⎿ Tip:` row between the spinner and the input's rule.
- `claude-2.1.353-real-busy-tip-narrow.ansi`: the same in a 26-column pane: the spinner frame is `*`, the tip wraps onto three rows, and the footer is cut to `es…`, so only the spinner row shows the running turn.
- `claude-2.1.353-real-idle-after-turn.ansi`: idle after a rejected edit, with the `⏸ manual mode on · ? for shortcuts` footer.
- `claude-2.1.353-real-background-agent.ansi`: the main turn finished while a background agent runs: an empty input, `✻ Waiting for 1 background agent to finish` above it, and the agent list below the footer. The registry said `busy` at the time.
- `claude-2.1.353-compacting.ansi` (derived): `claude-2.1.353-default-busy-empty.ansi` with its spinner row replaced by the compaction spinner a `/compact` typed at the prompt showed on Linux on December 31, 2026, `✽ Compacting conversation… (4s · ↓ 641 tokens)`. The registry said `busy` throughout, about five seconds.

The Codex captures show a `⚠ 1 warning · f2 to view` notice, right-aligned in the footer, because the temporary `CODEX_HOME` lay under `/tmp`. Tests also remove the notice to get the plain footer a session without warnings shows. The other dialog and transcript layouts in `TestScreenRecognition` (a boxed dialog, transcript views quoting a dialog, numbered drafts) are derived and named as such.

## Monitor permission dialog

`claude-2.1.353-monitor-dialog.txt` is a captured background-agent Monitor permission dialog. Session identifiers, machine and session names, and scratch paths are replaced with examples. It retains the dashed command separator, side-prefixed command, background-agent stop hint, and labeled final pane rule that distinguish this layout.
