package terminal

import "github.com/bkuberek/codeatc/internal/protocol"

// Stopping exposes stopping to the tests of package terminal_test: true until every step of a stop, the close of
// its tmux session included, has run.
func (h *Handler) Stopping(laneID string, generation int) bool { return h.stopping(laneID, generation) }

// WantRenames and Rename run a tmux_renames item the way a snapshot does, without the goroutine: what the newest
// snapshot wants, and one rename.
func (h *Handler) WantRenames(items []protocol.TmuxRenameItem) { h.wantRenames(items) }

// Rename applies one tmux_renames item and returns when it is done.
func (h *Handler) Rename(item protocol.TmuxRenameItem) { h.rename(item) }

// CodexNotice exposes codexNotice to the tests of package terminal_test.
func CodexNotice(atc, codexVersion string) []string { return codexNotice(atc, codexVersion) }

// SweepWorktrees runs the startup/daily cleanup synchronously for regression tests.
func SweepWorktrees(h *Handler) { h.sweepWorktrees(h.ctx) }
