package notifications

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/bkuberek/codeatc/internal/store"
	"github.com/bkuberek/codeatc/internal/store/storetest"
)

func TestQuietEndCombinesHeldArrivals(t *testing.T) {
	for _, mode := range []string{"digest", "seen", "prepared", "attempted"} {
		t.Run(mode, func(t *testing.T) {
			clock := storetest.NewClock(time.Date(2026, 12, 24, 12, 0, 0, 0, time.UTC))
			st := storetest.New(t, store.WithClock(clock.Now))
			v, err := openVault(t.TempDir(), false)
			must(t, err)
			m := &Module{st: st, v: v, now: clock.Now}
			var sent []envelope
			m.sent = func(_ store.NotificationDestination, p envelope) sendResult {
				sent = append(sent, p)
				return sendResult{Status: 204}
			}
			must(t, st.SaveNotificationDestination(t.Context(), store.NotificationDestination{ID: "alpha", Label: "Alpha", Provider: "webhook", Enabled: true, Primary: true}, false, store.SystemActor))
			rule := store.DefaultNotificationRule()
			rule.QuietStart, rule.QuietEnd, rule.Zone = "12:00", "13:00", "UTC"
			must(t, st.SetNotificationRule(t.Context(), "global", &rule, store.SystemActor))
			var frozenID string
			for seq := int64(1); seq <= 3; seq++ {
				msg, _, err := st.CreateMessage(t.Context(), store.NewMessage{Address: "owner", FromKind: store.FromSession, FromID: "alpha", SenderSeq: seq, Kind: store.MsgInstruction, Body: "Review the plan"})
				must(t, err)
				clock.Advance(time.Minute)
				must(t, m.dispatch(t.Context()))
				if seq == 2 && mode == "seen" {
					_, err = st.MarkInboxRead(t.Context(), []string{msg.ID}, false)
					must(t, err)
				}
				if seq == 1 && (mode == "prepared" || mode == "attempted") {
					// Model restart after payload preparation or a persisted attempt.
					jobs, err := st.DueNotificationJobs(t.Context(), clock.Now().Add(time.Hour).UnixMilli())
					must(t, err)
					if len(jobs) != 1 || jobs[0].BatchID == "" {
						t.Fatalf("missing held claim: %+v", jobs)
					}
					frozenID = jobs[0].BatchID
					raw, err := json.Marshal(envelope{Version: 1, ID: frozenID, Count: 1, Body: "Frozen preview"})
					must(t, err)
					payload, err := v.seal(frozenID, "webhook", raw)
					must(t, err)
					must(t, st.PrepareNotificationPayload(t.Context(), jobs, payload))
					if mode == "attempted" {
						must(t, st.BeginNotificationAttempt(t.Context(), jobs, clock.Now().UnixMilli()))
					}
				}
			}
			if len(sent) != 0 {
				t.Fatal("sent during quiet hours")
			}
			// Reconstruct the worker to exercise durable holds across restart.
			m = &Module{st: st, v: v, now: clock.Now, sent: m.sent}
			clock.Set(time.Date(2026, 12, 24, 13, 0, 0, 0, time.UTC))
			must(t, m.dispatch(t.Context()))
			want := 3
			if mode == "seen" {
				want = 2
			}
			if frozenID == "" {
				if len(sent) != 1 || sent[0].Count != want {
					t.Fatalf("quiet end delivered %+v; want one digest of %d", sent, want)
				}
			} else {
				clock.Advance(time.Minute)
				must(t, m.dispatch(t.Context()))
				if len(sent) != 2 {
					t.Fatalf("want frozen batch and new digest: %+v", sent)
				}
				var frozen, digest *envelope
				for i := range sent {
					if sent[i].ID == frozenID {
						frozen = &sent[i]
					} else {
						digest = &sent[i]
					}
				}
				if frozen == nil || frozen.Count != 1 || frozen.Body != "Frozen preview" || digest == nil || digest.Count != 2 {
					t.Fatalf("frozen identity or grouping changed: %+v", sent)
				}
			}
			pending, _, err := st.NotificationCounts(t.Context())
			must(t, err)
			if pending != 0 {
				t.Fatalf("%d jobs left behind", pending)
			}
		})
	}
}
