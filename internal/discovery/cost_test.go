package discovery_test

import (
	"math"
	"slices"
	"testing"
	"time"

	"github.com/bkuberek/codeatc/internal/discovery"
	"github.com/bkuberek/codeatc/internal/pricing"
	"github.com/bkuberek/codeatc/internal/protocol"
)

// fixturePrices prices the models of the fixtures, which are not all in the embedded table.
func fixturePrices(t *testing.T) *pricing.Table {
	t.Helper()
	table, err := pricing.Parse([]byte(`{"as_of":"2026-12-13","models":[
		{"provider":"claude","id":"claude-haiku-5-5","input":1,"cache_read":0.1,"cache_creation":1.25,"output":5},
		{"provider":"claude","id":"claude-opus-5-5","input":4,"cache_read":0.2,"cache_creation":5,"output":20},
		{"provider":"codex","id":"gpt-6.2-astra","input":2,"cache_read":0.2,"output":10},
		{"provider":"codex","id":"gpt-6.2-sol","input":3,"cache_read":0.3,"output":15}]}`))
	if err != nil {
		t.Fatal(err)
	}
	return table
}

func firstUsage(t *testing.T, r *rig) protocol.UsageSession {
	t.Helper()
	r.step(0)
	events := r.step(2 * time.Second)
	u := ofType(events, protocol.EventUsageSession)
	if len(u) == 0 {
		t.Fatalf("no usage.session in %v", types(events))
	}
	return decode[protocol.UsageSession](t, u[0])
}

func TestUsageSessionCarriesThePriceTableEstimate(t *testing.T) {
	prices := fixturePrices(t)
	for name, provider := range map[string]string{claudeIdle: protocol.ProviderClaude, codexIdle: protocol.ProviderCodex} {
		t.Run(name, func(t *testing.T) {
			r := newRigWith(t, caseNamed(t, name), func(c *discovery.Config) { c.Prices = prices })
			got := firstUsage(t, r)
			want, ok := prices.Cost(provider, got.Model, pricing.Tokens{Input: got.InputTokens, Output: got.OutputTokens, CacheRead: got.CacheReadTokens, CacheCreation: got.CacheCreationTokens})
			if !ok || want <= 0 {
				t.Fatalf("model %q is not priced or has no tokens: %+v", got.Model, got)
			}
			if got.CostUSD == nil || math.Abs(*got.CostUSD-want) > 1e-9 {
				t.Errorf("cost = %v, want %v for %+v", got.CostUSD, want, got)
			}
		})
	}
}

// X78: the encoded usage.session names its session's provider, so that atcd can tag it with that provider's login.
func TestUsageSessionNamesItsProvider(t *testing.T) {
	for name, provider := range map[string]string{claudeIdle: protocol.ProviderClaude, codexIdle: protocol.ProviderCodex} {
		t.Run(name, func(t *testing.T) {
			if got := firstUsage(t, newRig(t, caseNamed(t, name))); got.Provider != provider {
				t.Errorf("provider = %q, want %q", got.Provider, provider)
			}
		})
	}
}

func TestUsageSessionHasNoCostWithoutAPriceForTheModel(t *testing.T) {
	// The default has no price table: the field is absent, never 0.
	if got := firstUsage(t, newRig(t, caseNamed(t, claudeIdle))); got.CostUSD != nil {
		t.Errorf("cost = %v without a table", *got.CostUSD)
	}
	empty, err := pricing.Parse([]byte(`{"as_of":"2026-12-13","models":[]}`))
	if err != nil {
		t.Fatal(err)
	}
	r := newRigWith(t, caseNamed(t, claudeIdle), func(c *discovery.Config) { c.Prices = empty })
	if got := firstUsage(t, r); got.CostUSD != nil {
		t.Errorf("an unknown model has the cost %v", *got.CostUSD)
	}
}

func TestAClaudeSessionTakesTheStatusLineCostWhenThereIsOne(t *testing.T) {
	asked := map[string]bool{}
	r := newRigWith(t, caseNamed(t, claudeIdle), func(c *discovery.Config) {
		c.Prices = fixturePrices(t)
		c.SessionCost = func(provider, _ string) (float64, bool) {
			asked[provider] = true
			return 12.5, true
		}
	})
	if got := firstUsage(t, r); got.CostUSD == nil || *got.CostUSD != 12.5 {
		t.Errorf("cost = %v, want the status line's 12.5", got.CostUSD)
	}
	if !asked[protocol.ProviderClaude] {
		t.Error("the status line cost was never asked for")
	}
}

func warningsAfter(t *testing.T, name string) []string {
	t.Helper()
	r := newRigWith(t, caseNamed(t, name), nil)
	r.step(0)
	r.step(2 * time.Second)
	var warnings []string
	for _, ev := range ofType(r.step(2*discovery.ContextUnknownAfter), protocol.EventSessionUpdated) {
		warnings = decode[protocol.SessionRow](t, ev).Warnings
	}
	return warnings
}

func TestASessionWithNoContextUseAfterAMinuteGetsTheWarning(t *testing.T) {
	if got := warningsAfter(t, claudeNoReg); !slices.Contains(got, "context_unknown") {
		t.Errorf("warnings = %v, want context_unknown for a session with no transcript", got)
	}
	if got := warningsAfter(t, claudeIdle); slices.Contains(got, "context_unknown") {
		t.Errorf("warnings = %v: a session with a context use is warned", got)
	}
}

func TestACodexSessionNeverTakesTheStatusLineCost(t *testing.T) {
	r := newRigWith(t, caseNamed(t, codexIdle), func(c *discovery.Config) {
		c.Prices = fixturePrices(t)
		c.SessionCost = func(string, string) (float64, bool) { return 99, true }
	})
	if got := firstUsage(t, r); got.CostUSD != nil && *got.CostUSD == 99 {
		t.Error("a Codex session took the Claude status line's cost")
	}
}

// A status line drop file that appears after the first report (atcd starts before the status line writes) is
// reported in the next usage.session, with no append to the transcript.
func TestAStatusLineReadingThatAppearsLaterIsReported(t *testing.T) {
	var reading *discovery.ContextReading
	r := newRigWith(t, caseNamed(t, claudeIdle), func(c *discovery.Config) {
		c.SessionContext = func(string, string) *discovery.ContextReading { return reading }
	})
	first := firstUsage(t, r)
	if first.ContextWindowTokens == nil || *first.ContextWindowTokens != 200_000 {
		t.Fatalf("first window = %v, want the haiku table's 200000", first.ContextWindowTokens)
	}
	reading = &discovery.ContextReading{WindowTokens: 1_000_000, UsedPct: 18, UsedTokens: 177_742, At: r.now}
	u := ofType(r.step(discovery.UsageSessionMinGap+time.Second), protocol.EventUsageSession)
	if len(u) == 0 {
		t.Fatal("no usage.session after the status line reading appeared")
	}
	got := decode[protocol.UsageSession](t, u[len(u)-1])
	if *got.ContextWindowTokens != 1_000_000 || *got.ContextUsedTokens != 177_742 || *got.ContextPct != 17.77 {
		t.Errorf("context = %d of %d at %v, want 177742 of 1M at 17.77", *got.ContextUsedTokens, *got.ContextWindowTokens, *got.ContextPct)
	}
}
