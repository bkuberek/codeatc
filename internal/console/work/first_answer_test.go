package work_test

import (
	"context"
	"net/http"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/bkuberek/codeatc/internal/console/work"
	"github.com/bkuberek/codeatc/internal/protocol"
)

func TestASilentOpenTrackerFailsTheWorkView(t *testing.T) {
	timers, option := firstAnswerTimers(t)
	r := newRig(t, option)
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
	nextFirstAnswerTimer(t, timers).expire()
	failed := until(t, views, "the bounded first-answer failure", func(v work.View) bool { return v.Error != nil && !v.Reading })
	if failed.Error.Code != protocol.CodeMachineUnreachable || !strings.Contains(failed.Error.Message, "alpha did not send the tracker's first answer in time") {
		t.Fatalf("failure = %+v", failed.Error)
	}
}

func TestTheFirstTrackerAnswerAllowsAnUnchangedTrackerToStaySilent(t *testing.T) {
	for _, kind := range []string{"snapshot", "error"} {
		t.Run(kind, func(t *testing.T) {
			timers, option := firstAnswerTimers(t)
			r := newRig(t, option)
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
			// An accepted answer stops the deadline without an elapsed-time wait.
			timer := nextFirstAnswerTimer(t, timers)
			select {
			case <-timer.stopped:
			case <-time.After(5 * time.Second):
				t.Fatal("the first answer did not stop its timer")
			}
		})
	}
}

func TestRefreshRestartsATrackerAfterItsFirstAnswerFails(t *testing.T) {
	timers, option := firstAnswerTimers(t)
	r := newRig(t, option, work.WithTiming(2*time.Second, time.Hour, 0))
	m := r.machine("alpha", protocol.FeatureWork)
	checkout := t.TempDir()
	write(t, filepath.Join(checkout, "odd", "tasks", "T1.md"), "# First task\n")
	r.project(m, checkout)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	views := r.views(ctx, "demo")
	until(t, views, "reading", func(v work.View) bool { return v.Reading })
	var first protocol.RelayItem
	eventually(t, "the initial relay", func() bool {
		items := m.workRelays()
		if len(items) == 0 {
			return false
		}
		first = items[0]
		return true
	})
	conn, err := m.client.DialRelay(ctx, m.epoch, first.RelayID)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.CloseNow() }()
	ended := make(chan struct{})
	go func() { defer close(ended); _, _, _ = conn.Read(ctx) }()
	defer func() { cancel(); <-ended }()
	nextFirstAnswerTimer(t, timers).expire()
	until(t, views, "the first-answer failure", func(v work.View) bool { return v.Error != nil && !v.Reading })
	status, body := r.do(http.MethodPost, "/v1/projects/demo/work/refresh", nil)
	if status != http.StatusOK || !strings.Contains(body, `"refreshed":true`) {
		t.Fatalf("refresh after failure = %d %s", status, body)
	}
	until(t, views, "a new read", func(v work.View) bool { return v.Reading })
	served := m.serve(ctx)
	defer func() { cancel(); <-served }()
	v := until(t, views, "the refreshed tracker", func(v work.View) bool { return len(v.Items) == 1 && !v.Reading })
	nextFirstAnswerTimer(t, timers) // The refreshed read owns a separate, unfired timer.
	if v.Error != nil || v.Items[0].ID != "T1" {
		t.Fatalf("refreshed view = %+v", v)
	}
}

// Each relay owns a manual deadline. Channel handoff waits until read installed it.
type firstAnswerTimer struct {
	expire  func()
	stopped chan struct{}
}

func firstAnswerTimers(t *testing.T) (<-chan firstAnswerTimer, work.Option) {
	t.Helper()
	timers := make(chan firstAnswerTimer, 8)
	return timers, work.WithFirstAnswerTimer(func(wait time.Duration, expire func()) func() {
		if wait != work.ReadWait {
			t.Errorf("first-answer deadline = %v, want %v", wait, work.ReadWait)
		}
		timer := firstAnswerTimer{expire: expire, stopped: make(chan struct{})}
		timers <- timer
		var once sync.Once
		return func() { once.Do(func() { close(timer.stopped) }) }
	})
}

func nextFirstAnswerTimer(t *testing.T, timers <-chan firstAnswerTimer) firstAnswerTimer {
	t.Helper()
	select {
	case timer := <-timers:
		return timer
	case <-time.After(5 * time.Second):
		t.Fatal("the relay did not start its first-answer timer")
	}
	return firstAnswerTimer{}
}
