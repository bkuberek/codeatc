package work_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/bkuberek/codeatc/internal/console/work"
	"github.com/bkuberek/codeatc/internal/protocol"
)

func TestASilentOpenTrackerFailsTheWorkView(t *testing.T) {
	r := newRig(t, work.WithReadWait(100*time.Millisecond))
	m := r.machine("alpha", protocol.FeatureWork)
	r.project(m, t.TempDir())
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	views := r.views(ctx, "demo")
	until(t, views, "reading", func(v work.View) bool { return v.Reading })
	var item protocol.RelayItem
	eventually(t, "the requested relay", func() bool {
		items := m.workRelays()
		if len(items) == 0 {
			return false
		}
		item = items[0]
		return true
	})
	conn, err := m.client.DialRelay(ctx, m.epoch, item.RelayID)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.CloseNow() }()
	// Read services WebSocket pings, but supplies no tracker answer. Keepalive alone must not hold the view open.
	done := make(chan struct{})
	go func() { defer close(done); _, _, _ = conn.Read(ctx) }()
	defer func() { cancel(); <-done }()
	failed := until(t, views, "the bounded first-answer failure", func(v work.View) bool { return v.Error != nil && !v.Reading })
	if failed.Error.Code != protocol.CodeMachineUnreachable || !strings.Contains(failed.Error.Message, "alpha did not send the tracker's first answer in time") {
		t.Fatalf("failure = %+v", failed.Error)
	}
}

func TestTheFirstTrackerAnswerAllowsAnUnchangedTrackerToStaySilent(t *testing.T) {
	for _, kind := range []string{"snapshot", "error"} {
		t.Run(kind, func(t *testing.T) {
			r := newRig(t, work.WithReadWait(100*time.Millisecond))
			m := r.machine("alpha", protocol.FeatureWork)
			r.project(m, t.TempDir())
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			views := r.views(ctx, "demo")
			until(t, views, "reading", func(v work.View) bool { return v.Reading })
			var item protocol.RelayItem
			eventually(t, "the requested relay", func() bool {
				items := m.workRelays()
				if len(items) == 0 {
					return false
				}
				item = items[0]
				return true
			})
			conn, err := m.client.DialRelay(ctx, m.epoch, item.RelayID)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = conn.CloseNow() }()
			var frame protocol.Frame = protocol.NewWorkSnapshot(time.Now().UnixMilli(), nil, 0, nil)
			if kind == "error" {
				frame = protocol.NewErrorFrame("", protocol.WorkErrCheckoutMissing, "the checkout is missing")
			}
			data, err := protocol.EncodeFrame(frame)
			if err != nil {
				t.Fatal(err)
			}
			if err := conn.Write(ctx, websocket.MessageText, data); err != nil {
				t.Fatal(err)
			}
			until(t, views, "the first answer", func(v work.View) bool { return !v.Reading })
			// Silence is valid after an answer. Observe past the initial deadline; an erroneous deadline would publish a failure.
			deadline := time.NewTimer(300 * time.Millisecond)
			defer deadline.Stop()
			for {
				select {
				case v := <-views:
					if v.Error != nil && v.Error.Code == protocol.CodeMachineUnreachable {
						t.Fatalf("a quiet tracker failed: %+v", v.Error)
					}
				case <-deadline.C:
					return
				}
			}
		})
	}
}
