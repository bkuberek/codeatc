# Command prompt fixtures

The original fixtures derive from real styled `tmux capture-pane -e` output, retaining the input region and footer as `atc screen` would lay them out. The conversation is omitted. User metadata and other words are replaced with `example`; the ANSI styling and structural boundaries are preserved.

- `claude-2.1.353-empty.ansi`: Claude Code 2.1.353 during a busy turn, with a spinner, an empty `❯` input between rules, a session name in the upper rule, and a custom status and permission-mode footer below the lower rule. This fixture tests input recognition only; the session-state checks still control whether a command may be sent during a turn.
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

Additional mutations in tests are synthetic, including a cursor in the middle of input, overlay cleanup retaining a draft, and a running turn racing the post-typing check. The tests do not infer vim NORMAL from the absence of an INSERT indicator: they reject the resulting history-search layout before Enter.
