package console_test

import (
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/bkuberek/codeatc/internal/console"
	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/store"
	"github.com/bkuberek/codeatc/internal/testwait"
)

// socketModule has what the relay of the terminal task needs of the console: a machine route that upgrades with
// the relay subprotocol, and an owner route that upgrades for the browser.
type socketModule struct{}

func (socketModule) Register(r *console.Routes) error {
	echo := func(w http.ResponseWriter, req *http.Request, subprotocol string) {
		conn, err := websocket.Accept(w, req, &websocket.AcceptOptions{
			Subprotocols: []string{subprotocol},
			// The gate of the route has compared the Origin header with the console's own origin.
			InsecureSkipVerify: true,
		})
		if err != nil {
			return
		}
		defer func() { _ = conn.CloseNow() }()
		kind, data, err := conn.Read(req.Context())
		if err != nil {
			return
		}
		_ = conn.Write(req.Context(), kind, data)
		_ = conn.Close(websocket.StatusNormalClosure, "")
	}
	r.Machine(protocol.PatternRelay, func(w http.ResponseWriter, req *http.Request, _ store.Machine) error {
		echo(w, req, protocol.SubprotocolRelay)
		return nil
	}, console.EpochHeader(), console.Streaming())
	r.Owner("GET /v1/sessions/{lane_id}/attach", func(w http.ResponseWriter, req *http.Request, _ console.Owner) error {
		echo(w, req, protocol.SubprotocolAttach)
		return nil
	}, console.Streaming())
	return nil
}

func TestModulesCanUpgradeToWebSockets(t *testing.T) {
	h := newHarness(t, console.WithModules(socketModule{}))
	d := h.joined("beta")

	t.Run("a daemon dials its relay", func(t *testing.T) {
		conn, err := d.client.DialRelay(h.ctx(), d.epoch, protocol.NewULID())
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = conn.CloseNow() }()
		if err := conn.Write(h.ctx(), websocket.MessageText, []byte(`{"type":"ack"}`)); err != nil {
			t.Fatal(err)
		}
		_, got, err := conn.Read(h.ctx())
		if err != nil || string(got) != `{"type":"ack"}` {
			t.Errorf("echo = %q, %v", got, err)
		}
		stale, err := d.client.DialRelay(h.ctx(), d.epoch+5, protocol.NewULID())
		if err == nil {
			_ = stale.CloseNow()
		}
		refusedWith(t, err, protocol.CodeStaleEpoch)
	})

	t.Run("the owner's browser upgrades from the console's own page only", func(t *testing.T) {
		o := h.owner()
		url := "ws" + strings.TrimPrefix(h.srv.URL, "http") + "/v1/sessions/" + protocol.NewULID() + "/attach"
		header := func(origin string) http.Header {
			hd := http.Header{}
			hd.Set(console.HeaderTailscaleLogin, ownerLogin)
			hd.Set("Cookie", console.SessionCookie+"="+o.cookie.Value)
			if origin != "" {
				hd.Set("Origin", origin)
			}
			return hd
		}
		// dial returns the socket, or the status the console refused the upgrade with.
		dial := func(origin string) (*websocket.Conn, int, error) {
			conn, resp, err := websocket.Dial(h.ctx(), url, &websocket.DialOptions{HTTPHeader: header(origin), Subprotocols: []string{protocol.SubprotocolAttach}})
			status := 0
			if resp != nil {
				status = resp.StatusCode
				if resp.Body != nil {
					_ = resp.Body.Close()
				}
			}
			return conn, status, err
		}
		conn, _, err := dial(baseURL)
		if err != nil {
			t.Fatalf("dial from the console's page: %v", err)
		}
		defer func() { _ = conn.CloseNow() }()
		if err := conn.Write(h.ctx(), websocket.MessageBinary, []byte("ls\r")); err != nil {
			t.Fatal(err)
		}
		if _, got, err := conn.Read(h.ctx()); err != nil || string(got) != "ls\r" {
			t.Errorf("echo = %q, %v", got, err)
		}

		for _, origin := range []string{"", "https://evil.example"} {
			refused, status, err := dial(origin)
			if err == nil {
				_ = refused.CloseNow()
				t.Errorf("an upgrade with origin %q was accepted", origin)
				continue
			}
			if status != http.StatusForbidden {
				t.Errorf("origin %q: status %d, %v", origin, status, err)
			}
		}
	})

	// The log line of an upgrade says what happened to it, not zero.
	if !testwait.Until(3*time.Second, 5*time.Millisecond, func() bool { return strings.Contains(h.log.String(), "status=101") }) {
		t.Fatalf("the log does not show an upgrade: %s", h.log.String())
	}
}
