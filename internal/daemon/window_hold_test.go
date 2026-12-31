package daemon_test

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"testing"

	"github.com/bkuberek/codeatc/internal/daemon"
	"github.com/bkuberek/codeatc/internal/otel"
	"github.com/bkuberek/codeatc/internal/protocol"
)

var holdKey = strings.Repeat("ab", 32)

// holdingMetrics is a Metrics that holds window readings, as the collector does before its first detection, and
// tags what reaches the journal. Run emits one reading through the host, then stops holding and emits what it held.
type holdingMetrics struct {
	mu        sync.Mutex
	holding   bool
	held      []daemon.EventSpec
	sawTagged bool // HoldUsage saw a reading TagUsage had already tagged
	holds     int  // the readings HoldUsage held
	released  chan struct{}
}

func (m *holdingMetrics) Sink() otel.Sink {
	return otel.SinkFunc(func(otel.Batch) error { return nil })
}

func (m *holdingMetrics) Run(ctx context.Context, host daemon.Host, _ daemon.SessionSource) error {
	reading := daemon.EventSpec{Type: protocol.EventUsageWindow, Data: protocol.UsageWindow{
		Provider: protocol.ProviderCodex, WindowName: "weekly", UsedPct: 12, WindowMinutes: 10080,
		Source: protocol.WindowSourceCodex,
	}}
	if _, err := host.Emit(ctx, reading); err != nil {
		return err
	}
	m.mu.Lock()
	m.holding = false
	held := m.held
	m.held = nil
	m.mu.Unlock()
	for _, event := range held {
		if _, err := host.Emit(ctx, event); err != nil {
			return err
		}
	}
	close(m.released)
	<-ctx.Done()
	return nil
}

func (m *holdingMetrics) HoldUsage(event daemon.EventSpec) bool {
	w, ok := event.Data.(protocol.UsageWindow)
	if !ok {
		return false
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if w.SubscriptionKey != "" {
		m.sawTagged = true
	}
	if !m.holding {
		return false
	}
	m.held = append(m.held, event)
	m.holds++
	return true
}

func (m *holdingMetrics) TagUsage(event daemon.EventSpec) daemon.EventSpec {
	if w, ok := event.Data.(protocol.UsageWindow); ok {
		w.SubscriptionKey = holdKey
		event.Data = w
	}
	return event
}

// X77 review: the host's Emit holds a window reading before tagging it, journals nothing for a held one, and tags the
// reading when its release comes back through Emit.
func TestHostEmitHoldsAWindowAndTagsItsRelease(t *testing.T) {
	r := newRig(t)
	metrics := &holdingMetrics{holding: true, released: make(chan struct{})}
	r.start(func(c *daemon.Config) { c.Metrics = metrics })
	eventually(t, "the held reading released", func() bool {
		select {
		case <-metrics.released:
			return true
		default:
			return false
		}
	})
	windows := func() []protocol.Event {
		var out []protocol.Event
		for _, e := range r.console.Events() {
			if e.Type == protocol.EventUsageWindow {
				out = append(out, e)
			}
		}
		return out
	}
	eventually(t, "the released reading stored", func() bool {
		for _, e := range windows() {
			var w protocol.UsageWindow
			if json.Unmarshal(e.Data, &w) == nil && w.SubscriptionKey == holdKey {
				return true
			}
		}
		return false
	})
	if got := windows(); len(got) != 1 {
		t.Fatalf("the console stored %d window readings, want only the release of the held one", len(got))
	}
	metrics.mu.Lock()
	defer metrics.mu.Unlock()
	if metrics.holds != 1 {
		t.Fatalf("the host held %d readings, want 1", metrics.holds)
	}
	if metrics.sawTagged {
		t.Fatal("HoldUsage saw a tagged reading: the host tagged before holding")
	}
}
