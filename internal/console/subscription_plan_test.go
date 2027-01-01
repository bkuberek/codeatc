package console_test

import (
	"strings"
	"testing"
	"time"

	"github.com/bkuberek/codeatc/internal/protocol"
)

// Every usage event that carries a plan reports it as observed at the event's occurred_at, so a backlog uploaded
// late never rewinds the account's plan (data-model.md, "usage.subscription"). The report arrives while the
// stored plan is newer: it must leave the plan alone, which the store does only when handed the event time.
func TestUsageEventsCarryTheirOccurredAtToThePlan(t *testing.T) {
	key := strings.Repeat("ab", 32)
	cases := []struct {
		name  string
		event func(d *daemon, lane string, h *harness) protocol.Event
	}{
		{"usage.subscription", func(d *daemon, _ string, _ *harness) protocol.Event {
			return d.event(protocol.EventUsageSubscription, "", 0, protocol.UsageSubscription{
				Provider: protocol.ProviderClaude, SubscriptionKey: key, PlanType: "pro",
			})
		}},
		{"usage.session", func(d *daemon, lane string, _ *harness) protocol.Event {
			return d.event(protocol.EventUsageSession, lane, 1, protocol.UsageSession{
				Generation: 1, SubscriptionKey: key, PlanType: "pro", Source: protocol.UsageSourceTranscript,
			})
		}},
		{"usage.window", func(d *daemon, _ string, h *harness) protocol.Event {
			return d.event(protocol.EventUsageWindow, "", 0, protocol.UsageWindow{
				Provider: protocol.ProviderClaude, WindowName: "five_hour", UsedPct: 10, ResetsAt: h.nowMs() + 3600_000,
				WindowMinutes: 300, SubscriptionKey: key, PlanType: "pro", Source: protocol.WindowSourceStatusline,
			})
		}},
		{"usage.minute", func(d *daemon, lane string, h *harness) protocol.Event {
			return d.event(protocol.EventUsageMinute, lane, 1, protocol.UsageMinute{
				MinuteAt: h.nowMs() / 60_000 * 60_000, Provider: protocol.ProviderClaude, Model: "claude-opus",
				InputTokens: 1, RequestCount: 1, SubscriptionKey: key, PlanType: "pro",
			})
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h := newHarness(t)
			d := h.joined("beta")
			lane := d.mustBeat(report(), []protocol.SessionRow{h.row(100)}).Lanes[0].LaneID
			now := h.nowMs()
			current := d.event(protocol.EventUsageSubscription, "", 0, protocol.UsageSubscription{
				Provider: protocol.ProviderClaude, SubscriptionKey: key, PlanType: "max",
			})
			current.OccurredAt = now - time.Minute.Milliseconds()
			d.upload(current)
			stale := tc.event(d, lane, h)
			stale.OccurredAt = now - time.Hour.Milliseconds()
			if reply := d.upload(stale); len(reply.Rejected) != 0 {
				t.Fatalf("rejected: %+v", reply.Rejected)
			}
			subs, err := h.st.ListSubscriptions(h.ctx())
			if err != nil || len(subs) != 1 || subs[0].PlanType == nil {
				t.Fatal(subs, err)
			}
			if got := *subs[0].PlanType; got != "max" {
				t.Errorf("plan = %q after an older %s; want max: the event's occurred_at was not passed on", got, tc.name)
			}
		})
	}
}
