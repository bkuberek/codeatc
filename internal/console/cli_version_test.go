package console_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/bkuberek/codeatc/internal/console"
	"github.com/bkuberek/codeatc/internal/protocol"
)

// Each provider CLI's version reaches the machine view as the last report gave it. A version is what the CLI
// printed, so one too long or with characters a version does not have is stored and shown as unknown, and the rest
// of the report is kept.
func TestTheMachineViewCarriesEachProviderCLIVersionBounded(t *testing.T) {
	h := newHarness(t)
	o := h.owner()
	beta := h.joined("beta")
	rep := report()
	rep.Providers = []protocol.ProviderInfo{
		{Provider: protocol.ProviderClaude, Present: true, Version: "2.1.353", SignIn: protocol.SignedIn},
		{Provider: protocol.ProviderCodex, Present: true, Version: "0.179.0<img src=x>" + strings.Repeat("9", 300), SignIn: protocol.SignedIn},
	}
	if beat := beta.mustBeat(rep, nil); beat.ReportError != "" {
		t.Fatalf("report_error = %q: a bad version drops the version, not the report", beat.ReportError)
	}

	var one console.MachineView
	o.get("/v1/machines/"+beta.machineID).json(t, &one)
	want := []console.MachineProvider{
		{Provider: protocol.ProviderClaude, Present: true, Version: "2.1.353", SignIn: protocol.SignedIn},
		{Provider: protocol.ProviderCodex, Present: true, SignIn: protocol.SignedIn},
	}
	if len(one.Providers) != len(want) || one.Providers[0] != want[0] || one.Providers[1] != want[1] {
		t.Fatalf("providers = %+v, want %+v", one.Providers, want)
	}
	if listed := machineViews(t, o)["beta"].Providers; len(listed) != 2 || listed[0].Version != "2.1.353" || listed[1].Version != "" {
		t.Fatalf("the list's providers = %+v", listed)
	}
	if strings.Contains(string(one.Report), "img") {
		t.Fatalf("the stored report keeps the bad version: %s", one.Report)
	}
}

func TestAMachineWithNoReportHasNoProviders(t *testing.T) {
	h := newHarness(t)
	o := h.owner()
	beta := h.joined("beta")
	var raw map[string]json.RawMessage
	o.get("/v1/machines/"+beta.machineID).json(t, &raw)
	if string(raw["providers"]) != "[]" {
		t.Fatalf("providers = %s, want []", raw["providers"])
	}
}

// The session-open manifest is cleaned the same way: it is shown on the machine's page.
func TestTheManifestKeepsNoUnreadableCLIVersion(t *testing.T) {
	h := newHarness(t)
	beta := h.joinMachine("beta")
	_, err := beta.client.OpenSession(h.ctx(), protocol.SessionRequest{
		Protocol: protocol.Version, LabdVersion: "0.1.0",
		Manifest: protocol.Manifest{
			Hostname: "beta", OS: "linux", Arch: "amd64",
			Providers: []protocol.ProviderInfo{{Provider: protocol.ProviderClaude, Present: true, Version: "2.1.353 \x1b[31m", SignIn: protocol.SignedIn}},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	m, err := h.st.GetMachine(h.ctx(), beta.machineID)
	if err != nil {
		t.Fatal(err)
	}
	var manifest protocol.Manifest
	if err := json.Unmarshal(m.Manifest, &manifest); err != nil {
		t.Fatal(err)
	}
	if len(manifest.Providers) != 1 || manifest.Providers[0].Version != "" || !manifest.Providers[0].Present {
		t.Fatalf("manifest providers = %+v", manifest.Providers)
	}
}

// A busiest-process entry out of bounds is dropped; the report, and the other entries, are kept.
func TestABadTopProcessEntryDropsTheEntryNotTheReport(t *testing.T) {
	h := newHarness(t)
	o := h.owner()
	beta := h.joined("beta")
	rep := report()
	rep.Machine.TopProcesses = []protocol.TopProcess{
		{Name: "node", CPUPct: 180},
		{Name: "runaway", CPUPct: 1e9},
		{Name: "go", CPUPct: 40},
	}
	if beat := beta.mustBeat(rep, nil); beat.ReportError != "" {
		t.Fatalf("report_error = %q: a bad entry drops the entry, not the report", beat.ReportError)
	}
	var one console.MachineView
	o.get("/v1/machines/"+beta.machineID).json(t, &one)
	if !strings.Contains(string(one.Report), `"node"`) || !strings.Contains(string(one.Report), `"go"`) || strings.Contains(string(one.Report), "runaway") {
		t.Fatalf("the stored report = %s", one.Report)
	}
}
