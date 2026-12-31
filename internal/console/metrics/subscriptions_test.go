package metrics_test

import (
	"net/http"
	"strings"
	"testing"
	"time"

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

// X78: a session's counters are attributed by the key atcd tagged them with; a key tagged for another provider than
// the session's is not that session's login, and leaves the row unattributed.
func TestSessionCountersAreAttributedByTheirProvidersKey(t *testing.T) {
	r := newRig(t)
	r.join("alpha")
	session := r.session("claude", claudeSID, 4100)
	key := strings.Repeat("ab", 32)
	emit := func(kind string, data any, lane string, generation int, at time.Time) {
		t.Helper()
		if _, err := r.queue.Emit(r.ctx(), daemon.EventSpec{Type: kind, Data: data, LaneID: lane, Generation: generation, At: at}); err != nil {
			t.Fatal(err)
		}
	}
	counters := func(provider string) protocol.UsageSession {
		return protocol.UsageSession{Provider: provider, SubscriptionKey: key, PlanType: "max", Generation: 1, InputTokens: 12,
			Source: protocol.UsageSourceTranscript}
	}
	emit(protocol.EventUsageSubscription, protocol.UsageSubscription{Provider: "claude", SubscriptionKey: key, PlanType: "max"}, "", 0, t0)
	emit(protocol.EventUsageSession, counters("claude"), session.LaneID, 1, t0)
	r.upload()
	row, err := r.st.LatestSessionUsage(r.ctx(), session.LaneID, 1)
	if err != nil || row.SubscriptionID == nil {
		t.Fatalf("counters with the session's provider were not attributed: %+v, %v", row, err)
	}

	emit(protocol.EventUsageSession, counters("codex"), session.LaneID, 1, t0.Add(time.Minute))
	r.upload()
	row, err = r.st.LatestSessionUsage(r.ctx(), session.LaneID, 1)
	if err != nil || row.TakenAt != t0.Add(time.Minute).UnixMilli() || row.SubscriptionID != nil || row.Provider != "claude" {
		t.Fatalf("counters tagged for another provider = %+v, %v; want an unattributed Claude row", row, err)
	}
}

// A machine that reports the account's email names the subscription by it, on the owner's routes and on the limit
// cards, until the owner names it; an empty name gives it back.
func TestASubscriptionEventNamesTheSubscriptionByItsEmail(t *testing.T) {
	r := newRig(t)
	r.join("alpha")
	key := strings.Repeat("ab", 32)
	if _, err := r.queue.Emit(r.ctx(), daemon.EventSpec{Type: protocol.EventUsageSubscription, At: t0,
		Data: protocol.UsageSubscription{Provider: "codex", SubscriptionKey: key, PlanType: "pro", Email: "alice@example.com"}}); err != nil {
		t.Fatal(err)
	}
	r.upload()
	list := func() store.Subscription {
		t.Helper()
		var body struct {
			Subscriptions []store.Subscription `json:"subscriptions"`
		}
		r.owner.getJSON("/v1/usage/subscriptions", &body)
		if len(body.Subscriptions) != 1 {
			t.Fatalf("subscriptions = %+v", body.Subscriptions)
		}
		return body.Subscriptions[0]
	}
	cardName := func(id string) string {
		t.Helper()
		var body struct {
			Windows []metrics.WindowCard `json:"windows"`
		}
		r.owner.getJSON("/v1/usage/windows", &body)
		if len(body.Windows) != 1 || body.Windows[0].SubscriptionID != id {
			t.Fatalf("windows = %+v", body.Windows)
		}
		return body.Windows[0].SubscriptionName
	}

	sub := list()
	if sub.Name != "alice@example.com" || sub.Email == nil || *sub.Email != "alice@example.com" || sub.OwnerNamed {
		t.Fatalf("subscription = %+v", sub)
	}
	if _, err := r.st.RecordProviderWindow(r.ctx(), store.ProviderWindow{MachineID: r.machine.ID, Provider: "codex", WindowName: "weekly",
		ObservedAt: t0.UnixMilli(), UsedPct: 10, Source: store.SourceCodexTokenCount, SubscriptionID: &sub.ID}); err != nil {
		t.Fatal(err)
	}
	if got := cardName(sub.ID); got != "alice@example.com" {
		t.Fatalf("limit card subscription_name = %q", got)
	}

	if res := r.owner.send(http.MethodPatch, "/v1/usage/subscriptions/"+sub.ID, map[string]string{"name": "Personal"}); res.StatusCode != http.StatusOK {
		t.Fatal(res.StatusCode, string(res.Body))
	}
	if sub = list(); sub.Name != "Personal" || !sub.OwnerNamed || sub.Email == nil || *sub.Email != "alice@example.com" {
		t.Fatalf("after a rename = %+v", sub)
	}
	if got := cardName(sub.ID); got != "Personal" {
		t.Fatalf("limit card after a rename = %q", got)
	}

	// An empty name gives the subscription back to detection, and a bad one is refused.
	if res := r.owner.send(http.MethodPatch, "/v1/usage/subscriptions/"+sub.ID, map[string]string{"name": "two\nlines"}); res.StatusCode != http.StatusBadRequest {
		t.Fatalf("a name with a line break: %d %s", res.StatusCode, res.Body)
	}
	if res := r.owner.send(http.MethodPatch, "/v1/usage/subscriptions/"+sub.ID, map[string]string{"name": "  "}); res.StatusCode != http.StatusOK {
		t.Fatal(res.StatusCode, string(res.Body))
	}
	if sub = list(); sub.Name != "alice@example.com" || sub.OwnerNamed {
		t.Fatalf("after clearing the name = %+v", sub)
	}
	if got := cardName(sub.ID); got != "alice@example.com" {
		t.Fatalf("limit card after clearing = %q", got)
	}
	if res := r.owner.send(http.MethodPatch, "/v1/usage/subscriptions/no-such-subscription", map[string]string{"name": ""}); res.StatusCode != http.StatusNotFound {
		t.Fatalf("clearing an unknown subscription: %d %s", res.StatusCode, res.Body)
	}
}

// A Claude machine whose files were stale labeled its subscription with another account's email. A later report of the
// same key with the right email repairs the label and keeps the owner's name. The account the machine switched to is
// another subscription, and a report without an email never clears one.
func TestASubscriptionEventRepairsAMislabeledEmail(t *testing.T) {
	r := newRig(t)
	r.join("alpha")
	staleKey, liveKey := strings.Repeat("ab", 32), strings.Repeat("cd", 32)
	report := func(key, email string) {
		t.Helper()
		r.emit(daemon.EventSpec{Type: protocol.EventUsageSubscription, At: t0,
			Data: protocol.UsageSubscription{Provider: "claude", SubscriptionKey: key, PlanType: "max", Email: email}})
		r.upload()
	}
	list := func() map[string]store.Subscription {
		t.Helper()
		var body struct {
			Subscriptions []store.Subscription `json:"subscriptions"`
		}
		r.owner.getJSON("/v1/usage/subscriptions", &body)
		byEmail := map[string]store.Subscription{}
		for _, sub := range body.Subscriptions {
			if sub.Email == nil {
				t.Fatalf("a subscription has no email: %+v", sub)
			}
			byEmail[*sub.Email] = sub
		}
		if len(byEmail) != len(body.Subscriptions) {
			t.Fatalf("two subscriptions share an email: %+v", body.Subscriptions)
		}
		return byEmail
	}

	report(staleKey, "bob@example.com")
	mislabeled := list()["bob@example.com"]
	if mislabeled.ID == "" || mislabeled.Name != "bob@example.com" {
		t.Fatalf("subscription = %+v", mislabeled)
	}
	report(staleKey, "alice@example.com")
	got := list()
	if len(got) != 1 || got["alice@example.com"].ID != mislabeled.ID || got["alice@example.com"].Name != "alice@example.com" {
		t.Fatalf("the label was not repaired: %+v", got)
	}

	// The owner's name stays through another repair, and an empty email changes nothing.
	if res := r.owner.send(http.MethodPatch, "/v1/usage/subscriptions/"+mislabeled.ID, map[string]string{"name": "Personal"}); res.StatusCode != http.StatusOK {
		t.Fatal(res.StatusCode, string(res.Body))
	}
	report(staleKey, "")
	report(staleKey, "carol@example.com")
	got = list()
	if len(got) != 1 || got["carol@example.com"].ID != mislabeled.ID || got["carol@example.com"].Name != "Personal" {
		t.Fatalf("the owner's name or the email changed wrongly: %+v", got)
	}

	// The key the machine switched to is a second subscription with its own email.
	report(liveKey, "bob@example.com")
	got = list()
	if len(got) != 2 || got["bob@example.com"].ID == mislabeled.ID || got["carol@example.com"].ID != mislabeled.ID {
		t.Fatalf("the switch was not a second subscription: %+v", got)
	}
}
