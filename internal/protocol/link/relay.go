package link

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/coder/websocket"

	"github.com/bkuberek/codeatc/internal/protocol"
)

// DialRelay opens the relay socket that desired state asked for: GET /v1/machines/{id}/relays/{relay_id}
// with the credential, the epoch and the subprotocol lab.relay.v1. A refusal comes back as the console's own
// error (404 not_found for an unknown or expired relay, 409 stale_epoch). The connection reads messages of at
// most protocol.MaxRelayMessageBytes.
func (c *Client) DialRelay(ctx context.Context, epoch int64, relayID string) (*websocket.Conn, error) {
	header := http.Header{}
	c.authorize(header, epoch)
	conn, response, err := websocket.Dial(ctx, c.base+protocol.RelayPath(c.machineID, relayID), &websocket.DialOptions{
		HTTPClient:   c.http,
		HTTPHeader:   header,
		Subprotocols: []string{protocol.SubprotocolRelay},
	})
	if err != nil {
		if response != nil && response.StatusCode >= http.StatusBadRequest {
			defer response.Body.Close()
			return nil, readError(response)
		}
		return nil, c.transportError(ctx, err)
	}
	if conn.Subprotocol() != protocol.SubprotocolRelay {
		_ = conn.Close(websocket.StatusProtocolError, "wrong subprotocol")
		return nil, errors.New("the console did not accept the relay subprotocol")
	}
	conn.SetReadLimit(protocol.MaxRelayMessageBytes)
	return conn, nil
}

// KeepAlive pings a WebSocket every protocol.RelayPingEvery and closes it when a ping goes
// protocol.RelayPongWithin without its pong. Both ends of a relay run it, because the ping is how a dead
// peer (a laptop that slept) is noticed. It returns when the context ends, or with the error that closed
// the socket. The connection must have a goroutine reading from it, as the websocket library needs to see
// the pong.
func KeepAlive(ctx context.Context, conn *websocket.Conn) error {
	return KeepAliveEvery(ctx, conn, protocol.RelayPingEvery, protocol.RelayPongWithin)
}

// KeepAliveEvery is KeepAlive with its own timing, for tests of both ends. Each onSilent runs when a ping went
// unanswered, before the socket is closed, so a reader that sees the socket end can already tell why.
func KeepAliveEvery(ctx context.Context, conn *websocket.Conn, every, within time.Duration, onSilent ...func()) error {
	ticker := time.NewTicker(every)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
		}
		// The ping's context is not ctx: the websocket library closes a socket whose write is canceled, so ending
		// the keepalive while a ping is being written would drop the socket with no close frame, and a caller that
		// stops the keepalive and then closes the socket with a code would lose the code. The wait is bounded by
		// within all the same.
		pingCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), within)
		err := conn.Ping(pingCtx)
		cancel()
		if err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if !errors.Is(err, context.DeadlineExceeded) {
				// The socket closed under the ping: the peer or the caller ended it, and it was not silence.
				return fmt.Errorf("the socket closed: %w", err)
			}
			for _, f := range onSilent {
				f()
			}
			// The peer is not answering, so a close handshake would only wait for it.
			_ = conn.CloseNow()
			return fmt.Errorf("the peer did not answer a ping: %w", err)
		}
	}
}
