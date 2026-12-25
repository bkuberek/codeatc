package metrics_test

import (
	"net/http"
	"strings"
	"testing"

	"github.com/bkuberek/codeatc/internal/console/metrics"
	"github.com/bkuberek/codeatc/internal/daemon"
	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/store"
)

func TestSubscriptionAPIKeepsIdentitiesPrivateAndWindowsSeparate(t *testing.T) {
	r := newRig(t)
	r.join("alpha")
	first, err := r.st.ResolveSubscription(r.ctx(), r.machine.ID, "codex", strings.Repeat("ab", 32), "pro")
	if err != nil {
		t.Fatal(err)
	}
	second, err := r.st.ResolveSubscription(r.ctx(), r.machine.ID, "codex", strings.Repeat("cd", 32), "plus")
	if err != nil {
		t.Fatal(err)
	}
	for i, id := range []*string{first, second} {
		if _, err := r.st.RecordProviderWindow(r.ctx(), store.ProviderWindow{MachineID: r.machine.ID, Provider: "codex", WindowName: "weekly", ObservedAt: t0.UnixMilli() + int64(i), UsedPct: float64(10 + i), Source: store.SourceCodexTokenCount, SubscriptionID: id}); err != nil {
			t.Fatal(err)
		}
	}
	var windows struct {
		Windows []metrics.WindowCard `json:"windows"`
	}
	r.owner.getJSON("/v1/usage/windows", &windows)
	if len(windows.Windows) != 2 {
		t.Fatalf("subscriptions collapsed: %+v", windows.Windows)
	}
	var history struct {
		Readings []metrics.WindowPoint `json:"readings"`
	}
	r.owner.getJSON("/v1/usage/windows/history?provider=codex&window=weekly&subscription="+*first, &history)
	if len(history.Readings) != 1 || history.Readings[0].UsedPct != 10 {
		t.Fatal("window history mixed subscriptions")
	}
	reply := r.owner.get("/v1/usage/subscriptions")
	if reply.StatusCode != http.StatusOK {
		t.Fatal(reply.StatusCode, string(reply.Body))
	}
	for _, secret := range []string{strings.Repeat("ab", 32), strings.Repeat("cd", 32), "subscription_key", "hmac_secret"} {
		if strings.Contains(string(reply.Body), secret) {
			t.Fatal("subscription API exposed private detection material")
		}
	}
	if res := r.owner.send(http.MethodPatch, "/v1/usage/subscriptions/"+*first, map[string]string{"name": "Personal <subscription>"}); res.StatusCode != http.StatusOK {
		t.Fatal(res.StatusCode, string(res.Body))
	}
	if res := r.owner.send(http.MethodPut, "/v1/usage/subscriptions/assignment", map[string]string{"machine": "alpha", "provider": "codex", "subscription_id": *first}); res.StatusCode != http.StatusOK {
		t.Fatal(res.StatusCode, string(res.Body))
	}
	assignments, err := r.st.MachineSubscriptions(r.ctx())
	if err != nil || len(assignments) != 1 || !assignments[0].Manual {
		t.Fatal("assignment not saved", err)
	}
	if res := r.newBrowser().send(http.MethodPost, "/v1/usage/subscriptions", map[string]string{"provider": "codex", "name": "Unauthorized"}); res.StatusCode == http.StatusCreated {
		t.Fatal("anonymous subscription write succeeded")
	}
}

func TestSubscriptionEventsAttributeNewUsageWithoutRelabelingOldRows(t *testing.T) {
	r := newRig(t)
	r.join("alpha")
	session := r.session("claude", claudeSID, 4100)
	key := strings.Repeat("ab", 32)
	for _, spec := range []struct {
		kind       string
		data       any
		lane       string
		generation int
	}{
		{protocol.EventUsageSubscription, protocol.UsageSubscription{Provider: "claude", SubscriptionKey: key, PlanType: "max"}, "", 0},
		{protocol.EventUsageMinute, protocol.UsageMinute{Provider: "claude", MinuteAt: t0.UnixMilli() / 60000 * 60000, InputTokens: 12, SubscriptionKey: key}, session.LaneID, 1},
	} {
		if _, err := r.queue.Emit(r.ctx(), daemon.EventSpec{Type: spec.kind, Data: spec.data, LaneID: spec.lane, Generation: spec.generation, At: t0}); err != nil {
			t.Fatal(err)
		}
	}
	r.upload()
	rows, err := r.st.ListUsageMinutes(r.ctx(), store.UsageMinuteFilter{MachineID: r.machine.ID})
	if err != nil || len(rows) != 1 || rows[0].SubscriptionID == nil {
		t.Fatal("uploaded usage was not attributed", err)
	}
}
