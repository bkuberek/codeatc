package terminal

import (
	"context"
	"errors"

	"github.com/coder/websocket"

	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/protocol/link"
)

// openRelay opens the relay socket that desired state asked for and serves it until it ends (worker-protocol.md,
// "On-demand relay WebSocket"). The item stays in desired state until the socket opens or its time passes, so
// atcd may be asked again for a relay it has dialed: the journal and the set of items in progress make that a no-op.
func (h *Handler) openRelay(item protocol.RelayItem) {
	ctx := h.ctx
	key := relayKey(item.RelayID)
	if h.cfg.Now().UnixMilli() >= item.ExpiresAt {
		h.markApplied(key, "expired")
		return
	}
	conn, err := h.host.DialRelay(ctx, item.RelayID)
	switch {
	case err == nil:
	case protocol.IsCode(err, protocol.CodeNotFound):
		// The relay expired, or another atcd took it: nothing is waiting for this one.
		h.markApplied(key, "gone")
		return
	default:
		// The link will say what is wrong (a stale epoch, an unreachable console) and the next snapshot asks again.
		if ctx.Err() == nil {
			h.cfg.Logger.Warn("a relay socket could not be opened", "relay", item.RelayID, "kind", item.Kind, "error", err)
		}
		return
	}
	h.markApplied(key, "opened")
	defer func() { _ = conn.CloseNow() }()
	h.cfg.Logger.Info("relay open", "relay", item.RelayID, "kind", item.Kind, "lane", item.LaneID)

	// Both ends ping every 15 seconds and close a socket that answers none for 30: a laptop that slept is found out.
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	go func() {
		if err := link.KeepAlive(ctx, conn); err != nil && ctx.Err() == nil {
			h.cfg.Logger.Warn("a relay socket stopped answering", "relay", item.RelayID, "error", err)
			cancel()
		}
	}()

	switch item.Kind {
	case protocol.RelayAttach:
		h.serveAttach(ctx, item, conn)
	case protocol.RelayPane:
		h.servePane(ctx, item, conn)
	}
}

// sendFrame writes a text frame to the console.
func sendFrame(ctx context.Context, conn *websocket.Conn, frame protocol.Frame) error {
	data, err := protocol.EncodeFrame(frame)
	if err != nil {
		return err
	}
	return conn.Write(ctx, websocket.MessageText, data)
}

// finish tells the console why the relay ends and closes the socket normally.
func (h *Handler) finish(ctx context.Context, conn *websocket.Conn, reason, detail string) {
	// The exit frame is the last thing the console reads of a relay that ends on atcd's side.
	writeCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), closeWait)
	defer cancel()
	if err := sendFrame(writeCtx, conn, protocol.NewExit(reason, detail)); err != nil && !errors.Is(err, context.Canceled) {
		h.cfg.Logger.Debug("the exit frame could not be sent", "error", err)
	}
	_ = conn.Close(websocket.StatusNormalClosure, "")
}
