package delivery

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/bkuberek/codeatc/internal/protocol"
)

// watchInfo is where the admission of a message will show: the file of the session, and how far it was written
// before the message was delivered.
type watchInfo struct {
	provider  string
	sessionID string
	cwd       string
	path      string
	offset    int64
}

// start finds the session's transcript or rollout and notes its size, before the message is delivered, so that
// the watch reads what the delivery caused and nothing before it. A file that does not exist yet is read from its
// start.
func (d *Delivery) start(provider, sessionID, cwd string) watchInfo {
	info := watchInfo{provider: provider, sessionID: sessionID, cwd: cwd}
	info.path = d.locate(provider, sessionID, cwd)
	if info.path != "" {
		info.offset, _ = sizeOf(info.path)
	}
	return info
}

// locate finds the file a session writes its turns to.
func (d *Delivery) locate(provider, sessionID, cwd string) string {
	switch provider {
	case protocol.ProviderClaude:
		return transcriptPath(d.cfg.Home, cwd, sessionID)
	case protocol.ProviderCodex:
		return rolloutPath(d.cfg.Home, sessionID)
	}
	return ""
}

// route delivers the wrapped message through the routes of the recipient's provider, in the order of messaging.md.
// It returns the route that took it. An error that wraps errBusy says the only route there is needs an idle
// session; one that wraps errNoRoute says there is none.
func (d *Delivery) route(ctx context.Context, item protocol.MessageItem, row protocol.SessionRow, files []LocalFile) (string, watchInfo, error) {
	text := Wrap(item, files...)
	sessionID := row.ProviderSessionID
	if sessionID == "" {
		sessionID = item.ProviderSessionID
	}
	switch row.Provider {
	case protocol.ProviderClaude:
		return d.routeClaude(ctx, row, sessionID, text)
	case protocol.ProviderCodex:
		return d.routeCodex(ctx, sessionID, text)
	}
	return "", watchInfo{}, fmt.Errorf("%w: %q is no provider atcd delivers to", errNoRoute, row.Provider)
}

// routeClaude tries the messaging socket, then the tmux pane. The asyncRewake hook, the spec's second route, is
// not built: it is installed only if the socket proves unreliable, and nothing of it is specified for
// atcd to do.
func (d *Delivery) routeClaude(ctx context.Context, row protocol.SessionRow, sessionID, text string) (string, watchInfo, error) {
	info := d.start(protocol.ProviderClaude, sessionID, row.CWD)
	socket := ""
	if m := row.Messaging; m != nil && m.SocketPath != "" && m.Inbound != "hold" && m.Inbound != "refuse" {
		socket = m.SocketPath
	}
	pane := row.TmuxSocket != "" && row.TmuxTarget != ""
	if socket == "" && !pane {
		return "", info, fmt.Errorf("%w: the Claude Code session has no messaging socket that takes messages and is in no tmux pane", errNoRoute)
	}
	var failures []string
	if socket != "" {
		d.warnUntested(row)
		err := viaSocket(ctx, d.cfg.Dial, socket, text)
		if err == nil {
			return protocol.ViaClaudeSocket, info, nil
		}
		failures = append(failures, err.Error())
	}
	if pane {
		typer, err := d.cfg.Tmux(row.TmuxSocket)
		if err == nil && row.State != protocol.StateIdle {
			// Never into a session that works or waits for a permission, and no listing of the server for it.
			err = errBusy
		}
		target := ""
		if err == nil {
			target, err = paneTarget(ctx, typer, row)
		}
		if err == nil {
			err = viaTmux(ctx, typer, target, text, true)
		}
		switch {
		case err == nil:
			return protocol.ViaTmuxKeys, info, nil
		case errors.Is(err, errBusy):
			return "", info, err
		}
		failures = append(failures, err.Error())
	}
	return "", info, errors.New(strings.Join(failures, "; "))
}

// routeCodex is `codex queue`: Codex starts a turn on the message when the session is idle, and when its current
// turn ends if it is busy (spike S5), so no state of the session is waited for.
func (d *Delivery) routeCodex(ctx context.Context, thread, text string) (string, watchInfo, error) {
	if thread == "" {
		return "", watchInfo{}, fmt.Errorf("%w: the Codex session has no thread ID yet", errNoRoute)
	}
	info := d.start(protocol.ProviderCodex, thread, "")
	if err := d.cfg.Queue(ctx, thread, text); err != nil {
		return "", info, err
	}
	return protocol.ViaCodexQueue, info, nil
}

// warnUntested says once per session that the socket line is written to a version of Claude Code that no
// fixture pins: the line format is not documented (messaging.md, "Claude Code").
func (d *Delivery) warnUntested(row protocol.SessionRow) {
	if !hasWarning(row.Warnings, protocol.WarnUntestedVersion) {
		return
	}
	d.mu.Lock()
	seen := d.warned[string(row.LaneID)]
	d.warned[string(row.LaneID)] = true
	d.mu.Unlock()
	if !seen {
		d.log.Warn("delivering by messaging socket to a Claude Code version no fixture pins; the line format is undocumented",
			"lane", row.LaneID, "version", row.CLIVersion)
	}
}

func hasWarning(warnings []string, code string) bool {
	for _, w := range warnings {
		if w == code {
			return true
		}
	}
	return false
}
