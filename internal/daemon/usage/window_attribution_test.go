package usage

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/bkuberek/codeatc/internal/daemon"
	"github.com/bkuberek/codeatc/internal/protocol"
)

var testSecret = strings.Repeat("cd", 32)

// rolloutWindow is a Codex window reading as session discovery hands it to the journal: already encoded.
func rolloutWindow(t *testing.T, at time.Time) daemon.EventSpec {
	t.Helper()
	raw, err := json.Marshal(protocol.UsageWindow{
		Provider: protocol.ProviderCodex, WindowName: "weekly", UsedPct: 12, WindowMinutes: 10080,
		Source: protocol.WindowSourceCodex,
	})
	if err != nil {
		t.Fatal(err)
	}
	return daemon.EventSpec{Type: protocol.EventUsageWindow, At: at, Data: json.RawMessage(raw)}
}

func windowKey(t *testing.T, event daemon.EventSpec) string {
	t.Helper()
	w, ok := event.Data.(protocol.UsageWindow)
	if !ok {
		t.Fatalf("window data is %T", event.Data)
	}
	return w.SubscriptionKey
}

// X77: Codex rate-limit readings from rollouts reached the console with no key, so every one was stored
// unattributed.
func TestARolloutWindowCarriesTheCodexKey(t *testing.T) {
	e := newEmailRig(t)
	e.codex.set(codexAnswers{RateLimits: json.RawMessage(rateLimitsBeta)}, nil)
	e.poll()
	key := e.c.subscription(protocol.ProviderCodex).SubscriptionKey
	if key == "" {
		t.Fatal("no Codex detection")
	}
	tagged := e.c.TagUsage(rolloutWindow(t, e.clock.Now()))
	if got := windowKey(t, tagged); got != key {
		t.Fatalf("rollout window key = %q, want the detected one", got)
	}
}

// X77: a Codex read that fails says nothing about who is signed in, so it does not clear detection; only a run of
// failures longer than codexKeepFor does.
func TestAFailedCodexReadKeepsTheDetection(t *testing.T) {
	e := newEmailRig(t)
	e.codex.set(codexAnswers{RateLimits: json.RawMessage(rateLimitsBeta)}, nil)
	e.poll()
	key := e.c.subscription(protocol.ProviderCodex).SubscriptionKey

	e.codex.set(codexAnswers{}, errors.New("the app-server did not answer"))
	e.clock.Advance(time.Minute)
	e.poll()
	if got := e.reports(t, protocol.ProviderCodex); len(got) != 1 {
		t.Fatalf("a failed read reported %+v", got)
	}
	if got := windowKey(t, e.c.TagUsage(rolloutWindow(t, e.clock.Now()))); got != key {
		t.Fatalf("after a failed read the window key = %q, want the last detection's", got)
	}

	e.clock.Advance(codexKeepFor)
	e.poll()
	got := e.reports(t, protocol.ProviderCodex)
	if len(got) != 2 || got[1].SubscriptionKey != "" {
		t.Fatalf("reads failing past codexKeepFor reported %+v, want an empty key", got)
	}
}

// X77: before its first detection pass after atcd starts, a window reading waits instead of being journaled with no
// key; the pass releases it with the key.
func TestAWindowWaitsForTheFirstDetection(t *testing.T) {
	r := newRig(t)
	early := rolloutWindow(t, r.clock.Now())
	if !r.c.HoldUsage(early) {
		t.Fatal("a window before the secret was not held")
	}
	if got := r.host.ofType(protocol.EventUsageWindow); len(got) != 0 {
		t.Fatalf("held window journaled: %+v", got)
	}
	if err := r.c.Apply(context.Background(), protocol.DesiredState{SubscriptionHMACSecret: testSecret}); err != nil {
		t.Fatal(err)
	}
	if !r.c.HoldUsage(rolloutWindow(t, r.clock.Now())) {
		t.Fatal("a window before the first pass was not held")
	}
	r.c.subscriptions.claudeStatus = func(context.Context, []string) ([]byte, error) { return nil, errNoClaude }
	r.c.subscriptions.codexSession = func(context.Context, []string) (codexAnswers, error) {
		return codexAnswers{RateLimits: json.RawMessage(rateLimitsBeta)}, nil
	}
	r.clock.Advance(10 * time.Second)
	r.c.pollSubscriptions(context.Background())
	r.c.releaseWindows(context.Background())
	key := r.c.subscription(protocol.ProviderCodex).SubscriptionKey
	var released []daemon.EventSpec
	for _, ev := range r.host.ofType(protocol.EventUsageWindow) {
		if _, raw := ev.Data.(json.RawMessage); raw {
			released = append(released, ev)
		}
	}
	if len(released) != 2 {
		t.Fatalf("released %d held windows, want 2", len(released))
	}
	if got := windowKey(t, r.c.TagUsage(released[0])); key == "" || got != key {
		t.Fatalf("released window key = %q, want the first detection's", got)
	}
	if r.c.HoldUsage(rolloutWindow(t, r.clock.Now())) {
		t.Fatal("a window after the first detection was held")
	}
}

// X77: detection that never comes (an older console with no secret, a refused env file) holds windows only for
// detectionWait; then they are journaled as before, unattributed.
func TestHeldWindowsGoOutAfterTheWait(t *testing.T) {
	r := newRig(t)
	if !r.c.HoldUsage(rolloutWindow(t, r.clock.Now())) {
		t.Fatal("not held")
	}
	r.c.releaseWindows(context.Background())
	if got := r.host.ofType(protocol.EventUsageWindow); len(got) != 0 {
		t.Fatalf("released before detection or the wait: %+v", got)
	}
	r.clock.Advance(detectionWait)
	r.c.releaseWindows(context.Background())
	if got := r.host.ofType(protocol.EventUsageWindow); len(got) != 1 {
		t.Fatalf("released %d after the wait, want 1", len(got))
	}
	if r.c.HoldUsage(rolloutWindow(t, r.clock.Now())) {
		t.Fatal("a window after the wait was held")
	}
}

// X77 review: a held reading lives only in memory, and its source already counts it journaled, so a graceful stop
// journals it, unattributed when no detection came, and holds nothing after it.
func TestAStopJournalsTheHeldWindows(t *testing.T) {
	r := newRig(t)
	if !r.c.HoldUsage(rolloutWindow(t, r.clock.Now())) {
		t.Fatal("not held")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := r.c.Run(ctx, r.host, r.sessions); err != nil {
		t.Fatal(err)
	}
	got := r.host.ofType(protocol.EventUsageWindow)
	if len(got) != 1 {
		t.Fatalf("journaled %d held windows on stop, want 1", len(got))
	}
	if r.c.HoldUsage(rolloutWindow(t, r.clock.Now())) {
		t.Fatal("a window after the stop was held")
	}
}

// X77 review: after a sign-in through CodeATC the account may have changed, so a failed Codex read clears detection
// instead of keeping the old key.
func TestAFailedCodexReadAfterASignInClearsTheDetection(t *testing.T) {
	e := newEmailRig(t)
	e.codex.set(codexAnswers{RateLimits: json.RawMessage(rateLimitsBeta)}, nil)
	e.poll()
	if e.c.subscription(protocol.ProviderCodex).SubscriptionKey == "" {
		t.Fatal("no Codex detection")
	}
	e.c.WakeSubscriptions()
	e.codex.set(codexAnswers{}, errors.New("the app-server did not answer"))
	e.clock.Advance(time.Minute)
	e.poll()
	got := e.reports(t, protocol.ProviderCodex)
	if len(got) != 2 || got[1].SubscriptionKey != "" {
		t.Fatalf("a failed read after a sign-in reported %+v, want an empty key", got)
	}
	if key := windowKey(t, e.c.TagUsage(rolloutWindow(t, e.clock.Now()))); key != "" {
		t.Fatalf("after a failed read following a sign-in the window key = %q, want none", key)
	}
}

// X77 review: the keep is for a read that failed; an answer naming no account (a sign-out) clears detection on that
// very pass.
func TestACodexAnswerWithNoAccountClearsTheDetectionAtOnce(t *testing.T) {
	e := newEmailRig(t)
	e.codex.set(codexAnswers{RateLimits: json.RawMessage(rateLimitsBeta)}, nil)
	e.poll()
	if e.c.subscription(protocol.ProviderCodex).SubscriptionKey == "" {
		t.Fatal("no Codex detection")
	}
	e.codex.set(codexAnswers{RateLimits: json.RawMessage(`{"rateLimits":{"planType":"pro"}}`)}, nil)
	e.clock.Advance(time.Minute)
	e.poll()
	got := e.reports(t, protocol.ProviderCodex)
	if len(got) != 2 || got[1].SubscriptionKey != "" {
		t.Fatalf("an answer with no account reported %+v, want an empty key on that pass", got)
	}
}
