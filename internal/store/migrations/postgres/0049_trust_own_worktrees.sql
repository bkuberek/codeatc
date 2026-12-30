-- The project setting "Trust the project's own worktrees automatically" (terminal.md, "First-run dialogs"): atcd answers
-- Claude Code's trust dialog for a launch's own worktree or checkout. On by default, for existing projects too.
ALTER TABLE projects ADD COLUMN trust_own_worktrees BOOLEAN NOT NULL DEFAULT TRUE;
