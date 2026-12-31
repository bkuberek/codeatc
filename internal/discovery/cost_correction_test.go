package discovery_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/bkuberek/codeatc/internal/discovery"
	"github.com/bkuberek/codeatc/internal/discovery/proc"
	"github.com/bkuberek/codeatc/internal/protocol"
)

func TestQ9LateStatusLineCostMustReachUsageEvent(t *testing.T) {
	available := false
	r := newRigWith(t, caseNamed(t, claudeIdle), func(c *discovery.Config) {
		c.Prices = fixturePrices(t)
		c.SessionCost = func(string, string) (float64, bool) { return 12.5, available }
	})
	first := firstUsage(t, r)
	if first.CostUSD == nil || *first.CostUSD == 12.5 {
		t.Fatalf("initial estimate=%v", first.CostUSD)
	}
	available = true
	events := r.step(discovery.UsageSessionMinGap + time.Second)
	found := false
	for _, event := range ofType(events, protocol.EventUsageSession) {
		got := decode[protocol.UsageSession](t, event)
		if got.CostUSD != nil && *got.CostUSD == 12.5 {
			found = true
		}
	}
	if !found {
		t.Fatal("statusline cost became available, but no usage.session corrected the original price estimate")
	}
}

func TestCostOnlyCorrectionsRespectGapAndDoNotRepeat(t *testing.T) {
	for _, name := range []string{"estimate", "unknown", "same-value-source", "zero", "withdrawn"} {
		t.Run(name, func(t *testing.T) {
			available := name == "withdrawn"
			cost := 12.5
			r := newRigWith(t, caseNamed(t, claudeIdle), func(c *discovery.Config) {
				if name != "unknown" && name != "withdrawn" {
					c.Prices = fixturePrices(t)
				}
				c.SessionCost = func(string, string) (float64, bool) { return cost, available }
			})
			first := firstUsage(t, r)
			if name == "same-value-source" {
				cost = *first.CostUSD
			}
			if name == "zero" {
				cost = 0
			}
			available = !available
			if got := ofType(r.step(3*time.Second), protocol.EventUsageSession); len(got) != 0 {
				t.Fatal("cost correction bypassed reporting gap")
			}
			events := ofType(r.step(discovery.UsageSessionMinGap), protocol.EventUsageSession)
			if len(events) != 1 {
				t.Fatalf("got %d corrections, want one", len(events))
			}
			got := decode[protocol.UsageSession](t, events[0])
			if available && (got.CostUSD == nil || *got.CostUSD != cost) {
				t.Fatalf("correction = %+v, want cost %v", got, cost)
			}
			if !available && got.CostUSD != nil {
				t.Fatal("withdrawn estimate should become unknown")
			}
			got.CostUSD, first.CostUSD = nil, nil
			if !reflect.DeepEqual(got, first) {
				t.Fatalf("cost-only correction changed other usage: got %+v, first %+v", got, first)
			}
			if again := ofType(r.step(discovery.UsageSessionMinGap), protocol.EventUsageSession); len(again) != 0 {
				t.Fatal("unchanged cost emitted again")
			}
		})
	}
}

func TestFinalCostOnlyCorrectionBypassesGap(t *testing.T) {
	available := false
	r := newRigWith(t, caseNamed(t, claudeIdle), func(c *discovery.Config) {
		c.Prices = fixturePrices(t)
		c.SessionCost = func(string, string) (float64, bool) { return 12.5, available }
	})
	firstUsage(t, r)
	available = true
	r.procs.Procs = proc.NewTable(nil)
	events := r.step(3 * time.Second)
	usage := ofType(events, protocol.EventUsageSession)
	if len(ofType(events, protocol.EventSessionEnded)) != 1 || len(usage) != 1 {
		t.Fatalf("want final correction and session end, got %v", types(events))
	}
	if got := decode[protocol.UsageSession](t, usage[0]); got.CostUSD == nil || *got.CostUSD != 12.5 {
		t.Fatalf("final correction = %+v", got)
	}
}

func TestRetiredGenerationReportsCostOnlyCorrection(t *testing.T) {
	available := false
	oldID := ""
	r := newRigWith(t, caseNamed(t, claudeIdle), func(c *discovery.Config) {
		c.Prices = fixturePrices(t)
		c.SessionCost = func(_, id string) (float64, bool) { return 12.5, available && id == oldID }
	})
	firstUsage(t, r)
	regPath := filepath.Join(r.home, ".claude", "sessions", "207.json")
	raw, err := os.ReadFile(regPath)
	if err != nil {
		t.Fatal(err)
	}
	var reg map[string]any
	if err := json.Unmarshal(raw, &reg); err != nil {
		t.Fatal(err)
	}
	oldID = reg["sessionId"].(string)
	reg["sessionId"] = "11111111-2222-4333-8444-555555555555"
	reg["updatedAt"] = r.now.Add(3 * time.Second).UnixMilli()
	raw, err = json.Marshal(reg)
	if err != nil {
		t.Fatal(err)
	}
	mustWrite(t, regPath, string(raw))
	available = true
	events := r.step(6 * time.Second)
	if len(ofType(events, protocol.EventSessionProviderSessionBound)) != 1 {
		t.Fatalf("generation did not change: %v", types(events))
	}
	usage := ofType(events, protocol.EventUsageSession)
	if len(usage) != 1 || usage[0].Generation != 1 {
		t.Fatalf("want retired generation correction, got %v", types(events))
	}
	if got := decode[protocol.UsageSession](t, usage[0]); got.CostUSD == nil || *got.CostUSD != 12.5 {
		t.Fatalf("retired correction = %+v", got)
	}
}
