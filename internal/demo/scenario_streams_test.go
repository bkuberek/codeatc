package demo

import (
	"encoding/json"
	"strings"
	"testing"
)

// Harbor has three streams and a budget guard with a daily cap, so a project's Overview shows both (demo.md, "Scenario").
// The demo run itself seeds them through the store; this checks the scenario without the long demo run.
func TestHarborHasStreamsAndABudgetGuard(t *testing.T) {
	for _, p := range Projects {
		if p.Slug != "harbor" {
			continue
		}
		var slugs []string
		for _, s := range p.Streams {
			slugs = append(slugs, s.Slug)
		}
		if strings.Join(slugs, ",") != "payments,orders,web" || p.Streams[0].MaxWorkers != 2 {
			t.Errorf("Harbor's streams = %v", slugs)
		}
		var economy struct {
			BudgetGuard bool     `json:"budget_guard"`
			DailyCap    *float64 `json:"daily_spend_cap_usd"`
		}
		if err := json.Unmarshal([]byte(p.Economy), &economy); err != nil || !economy.BudgetGuard || economy.DailyCap == nil || *economy.DailyCap != 500 {
			t.Errorf("Harbor's economy = %q (%v)", p.Economy, err)
		}
		return
	}
	t.Fatal("the scenario has no Harbor")
}
