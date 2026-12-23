package main

import (
	"log/slog"

	"github.com/bkuberek/codeatc/internal/daemon"
	"github.com/bkuberek/codeatc/internal/daemon/discover"
	"github.com/bkuberek/codeatc/internal/daemon/terminal"
	"github.com/bkuberek/codeatc/internal/discovery"
	"github.com/bkuberek/codeatc/internal/protocol"
)

// terminalHandler is what `atcd run` applies desired state with: launches, stops, relay sockets and worktree
// removals (terminal.md). It manages the console's own tmux server, `tmux -L codeatc`.
//
// launches is told of each managed launch, so that a managed Claude session binds with method flag before its
// registry file appears. It may be nil: a launch still works, and discovery binds the provider session from the
// provider's own files.
func terminalHandler(logger *slog.Logger, launches terminal.Discovery) daemon.DesiredHandler {
	return terminal.New(terminal.Config{Logger: logger, Discovery: launches})
}

// launchNotes adapts session discovery to terminal.Discovery: a terminal.Launch is a discovery.Launch.
type launchNotes struct{ source *discover.Source }

func (n launchNotes) NoteLaunch(l terminal.Launch) {
	n.source.NoteLaunch(discovery.Launch(l))
}

// ConversationHolder finds the live session of discovery's last snapshot that holds a provider's conversation, so a
// resume launch fails with conversation_in_use before it starts a second writer (terminal.md, "Launch flow").
func (n launchNotes) ConversationHolder(provider, providerSessionID string) (string, bool) {
	rows, _ := n.source.Snapshot()
	return conversationHolder(rows, provider, providerSessionID)
}

// conversationHolder is the lane of the first live row of a provider with the provider session ID.
func conversationHolder(rows []protocol.SessionRow, provider, providerSessionID string) (string, bool) {
	if providerSessionID == "" {
		return "", false
	}
	for _, row := range rows {
		if row.Provider == provider && row.ProviderSessionID == providerSessionID && row.State != protocol.StateEnded {
			return string(row.LaneID), true
		}
	}
	return "", false
}
