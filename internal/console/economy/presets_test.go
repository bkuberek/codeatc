package economy_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/bkuberek/codeatc/internal/console/economy"
	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/store"
)

func applied(t *testing.T, p economy.Preset) store.Economy {
	t.Helper()
	merged, err := store.MergeEconomy(nil, p.EconomyPatch())
	if err != nil {
		t.Fatalf("preset %s does not apply: %v", p.Name, err)
	}
	return store.ParseEconomy(merged)
}

func TestTheEmbeddedPresetsParse(t *testing.T) {
	f, err := economy.Default()
	if err != nil {
		t.Fatal(err)
	}
	if f.AsOf == "" || len(f.Presets) != 2 {
		t.Fatalf("presets = %+v", f)
	}
}

// The Defaults preset is the settings' own defaults, key by key, so it stays in step with the registry.
func TestTheDefaultsPresetIsTheSettingsDefaults(t *testing.T) {
	f, _ := economy.Default()
	p, _ := f.Find(store.PresetDefaults)
	got := applied(t, p)
	want := store.ParseEconomy(nil)
	if got.Preset != store.PresetDefaults {
		t.Fatalf("preset = %q", got.Preset)
	}
	got.Preset = ""
	a, _ := json.Marshal(got)
	b, _ := json.Marshal(want)
	if string(a) != string(b) {
		t.Fatalf("the Defaults preset differs from the defaults:\n got %s\nwant %s", a, b)
	}
	if p.Project["stop_idle_workers_after_minutes"] != 30 {
		t.Fatalf("project = %v", p.Project)
	}
}

// The Economy preset is the Economy column of proposal 0011's "Settings and UI" table and its Tiers table.
func TestTheEconomyPresetFollowsTheProposal(t *testing.T) {
	f, _ := economy.Default()
	p, _ := f.Find(store.PresetEconomy)
	e := applied(t, p)
	if e.CoordinatorCompactAboveTokens != 150000 || e.ReuseBelowTokens != 100000 || e.DigestHoldMinutes != 30 || e.DigestMaxItems != 10 ||
		!e.ReviewSizing || e.Enabled || !e.BugsFirst || e.TierChoice != store.TierChoiceCoordinator || e.DefaultTier != protocol.TierStandard ||
		e.Escalation != store.EscalationCoordinator || e.EscalateAfterReviewRounds != 2 || e.DailySpendCapUSD != nil {
		t.Fatalf("economy = %+v", e)
	}
	want := map[string][2]store.TierEntry{
		protocol.TierLight:       {{Model: "sonnet", Effort: "medium"}, {Effort: "low"}},
		protocol.TierStandard:    {{Model: "sonnet", Effort: "high"}, {Effort: "medium"}},
		protocol.TierDeep:        {{Model: "opus", Effort: "high"}, {Effort: "high"}},
		protocol.TierCoordinator: {{Model: "sonnet", Effort: "medium"}, {Effort: "low"}},
	}
	for tier, w := range want {
		if e.Entry(tier, protocol.ProviderClaude) != w[0] || e.Entry(tier, protocol.ProviderCodex) != w[1] {
			t.Fatalf("%s = %+v, %+v", tier, e.Entry(tier, protocol.ProviderClaude), e.Entry(tier, protocol.ProviderCodex))
		}
	}
	if p.Project["stop_idle_workers_after_minutes"] != 10 {
		t.Fatalf("project = %v", p.Project)
	}
}

// A preset with an unknown key, a missing one, a value out of range or the budget guard switch fails, as does an
// unknown project setting.
func TestAPresetOutOfStepWithTheRegistryFails(t *testing.T) {
	f, _ := economy.Default()
	raw, err := json.Marshal(f)
	if err != nil {
		t.Fatal(err)
	}
	for name, edit := range map[string]func(p *economy.Preset){
		"unknown key":  func(p *economy.Preset) { p.Economy["lean_profile_x"] = json.RawMessage("true") },
		"missing key":  func(p *economy.Preset) { delete(p.Economy, "digest_max_items") },
		"out of range": func(p *economy.Preset) { p.Economy["soft_pct"] = json.RawMessage("200") },
		"guard switch": func(p *economy.Preset) { p.Economy["budget_guard"] = json.RawMessage("true") },
		"bad tier effort": func(p *economy.Preset) {
			p.Economy["tiers"] = json.RawMessage(`{"light":{"claude":{"model":"","effort":"turbo"}}}`)
		},
		"project unknown":  func(p *economy.Preset) { p.Project["max_workers"] = 3 },
		"project in range": func(p *economy.Preset) { p.Project["stop_idle_workers_after_minutes"] = -1 },
	} {
		var copied economy.File
		if err := json.Unmarshal(raw, &copied); err != nil {
			t.Fatal(err)
		}
		edit(&copied.Presets[1])
		b, _ := json.Marshal(copied)
		if _, err := economy.Parse(b); err == nil {
			t.Errorf("%s: the presets parsed", name)
		} else if !strings.Contains(err.Error(), "economy") {
			t.Errorf("%s: %v", name, err)
		}
	}
}
