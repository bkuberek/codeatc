package usage

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/bkuberek/codeatc/internal/daemon"
	"github.com/bkuberek/codeatc/internal/protocol"
)

// transcriptSession is a session's counters as session discovery hands them to the journal: encoded by
// protocol.NewEvent, the way the discovery source passes event.Data to Emit.
func transcriptSession(t *testing.T, at time.Time, provider string) daemon.EventSpec {
	t.Helper()
	ev, err := protocol.NewEvent(0, "", protocol.EventUsageSession, at.UnixMilli(), "lane-alpha", 1, protocol.UsageSession{
		Provider: provider, Generation: 1, InputTokens: 10, OutputTokens: 5, Source: protocol.UsageSourceTranscript,
	})
	if err != nil {
		t.Fatal(err)
	}
	return daemon.EventSpec{Type: ev.Type, At: at, LaneID: "lane-alpha", Generation: 1, Data: ev.Data}
}

func countersKey(t *testing.T, event daemon.EventSpec) string {
	t.Helper()
	s, ok := event.Data.(protocol.UsageSession)
	if !ok {
		t.Fatalf("session data is %T", event.Data)
	}
	return s.SubscriptionKey
}

// X78: every session_usage row from transcripts was stored unattributed, because session discovery's usage.session
// reached TagUsage encoded and with no provider.
func TestATranscriptSessionCarriesTheKey(t *testing.T) {
	e := newEmailRig(t)
	e.codex.set(codexAnswers{RateLimits: json.RawMessage(rateLimitsBeta)}, nil)
	e.poll()
	key := e.c.subscription(protocol.ProviderCodex).SubscriptionKey
	if key == "" {
		t.Fatal("no Codex detection")
	}
	tagged := e.c.TagUsage(transcriptSession(t, e.clock.Now(), protocol.ProviderCodex))
	if got := countersKey(t, tagged); got != key {
		t.Fatalf("transcript session key = %q, want the detected one", got)
	}
	if tagged.Data.(protocol.UsageSession).Provider != protocol.ProviderCodex {
		t.Fatalf("tagged session lost its provider: %+v", tagged.Data)
	}
	claude := e.c.subscription(protocol.ProviderClaude).SubscriptionKey
	if got := countersKey(t, e.c.TagUsage(transcriptSession(t, e.clock.Now(), protocol.ProviderClaude))); got == key || got != claude {
		t.Fatalf("a Claude session's key = %q, want Claude's %q, not Codex's", got, claude)
	}
}

// X78: counters that name no provider (an older engine) cannot be keyed; they go out as they came, and do not wait.
func TestCountersWithNoProviderAreLeftAsTheyCame(t *testing.T) {
	r := newRig(t)
	event := transcriptSession(t, r.clock.Now(), "")
	if r.c.HoldUsage(event) {
		t.Fatal("counters with no provider were held")
	}
	if got := r.c.TagUsage(event); string(got.Data.(json.RawMessage)) != string(event.Data.(json.RawMessage)) {
		t.Fatalf("counters with no provider were changed: %s", got.Data)
	}
}

// X78: like a window reading, a session's counters wait after atcd starts for their provider's first detection pass,
// and the pass releases them with the key.
func TestTranscriptCountersWaitForTheFirstDetection(t *testing.T) {
	r := newRig(t)
	if !r.c.HoldUsage(transcriptSession(t, r.clock.Now(), protocol.ProviderCodex)) {
		t.Fatal("counters before the secret were not held")
	}
	if err := r.c.Apply(context.Background(), protocol.DesiredState{SubscriptionHMACSecret: testSecret}); err != nil {
		t.Fatal(err)
	}
	r.c.subscriptions.claudeStatus = func(context.Context, []string) ([]byte, error) { return nil, errNoClaude }
	r.c.subscriptions.codexSession = func(context.Context, []string) (codexAnswers, error) {
		return codexAnswers{RateLimits: json.RawMessage(rateLimitsBeta)}, nil
	}
	r.clock.Advance(10 * time.Second)
	r.c.pollSubscriptions(context.Background())
	if got := r.host.ofType(protocol.EventUsageSession); len(got) != 0 {
		t.Fatalf("held counters journaled before the release: %+v", got)
	}
	r.c.releaseWindows(context.Background())
	key := r.c.subscription(protocol.ProviderCodex).SubscriptionKey
	released := r.host.ofType(protocol.EventUsageSession)
	if len(released) != 1 {
		t.Fatalf("released %d held counters, want 1", len(released))
	}
	if got := countersKey(t, r.c.TagUsage(released[0])); key == "" || got != key {
		t.Fatalf("released counters key = %q, want the first detection's", got)
	}
	if r.c.HoldUsage(transcriptSession(t, r.clock.Now(), protocol.ProviderCodex)) {
		t.Fatal("counters after the first detection were held")
	}
}
