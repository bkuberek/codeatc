# Command prompt fixtures

These two fixtures derive from real styled `tmux capture-pane -e` output, retaining the input region and footer as `atc screen` would lay them out. The conversation is omitted. User metadata and other words are replaced with `example`; the ANSI styling and structural boundaries are preserved.

- `claude-2.1.353-empty.ansi`: Claude Code 2.1.353 during a busy turn, with a spinner, an empty `❯` input between rules, a session name in the upper rule, and a custom status and permission-mode footer below the lower rule. This fixture tests input recognition only; the session-state checks still control whether a command may be sent during a turn.
- `codex-0.172.0-empty.ansi`: Codex CLI 0.172.0 at an empty `›` composer, with a dim placeholder, a metadata line and the `← for agents · ? for shortcuts` footer, without a lower rule.

The variants in `TestSyntheticCommandPromptStatusLayouts` are explicitly synthetic. No real background-shell, monitor, vim-mode, or queued-message captures were available. Those variants verify that text outside a known input boundary is allowed and that unknown or nonempty input remains refused; they do not claim capture-backed support for a mode's actual layout.
