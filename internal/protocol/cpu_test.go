package protocol_test

import (
	"math"
	"reflect"
	"strings"
	"testing"

	"github.com/bkuberek/codeatc/internal/protocol"
)

func TestCPUStringsKeepOnlyShortPrintableText(t *testing.T) {
	for in, want := range map[string]string{
		"AMD Ryzen 7 5800X 8-Core Processor":          "AMD Ryzen 7 5800X 8-Core Processor",
		"  Intel(R)  Core(TM)\ti7-1185G7 @ 3.00GHz  ": "Intel(R) Core(TM) i7-1185G7 @ 3.00GHz",
		"Apple M1 Pro":           "Apple M1 Pro",
		"bad\x1b[31m\u202e":      "bad[31m",
		strings.Repeat("x", 200): strings.Repeat("x", protocol.MaxCPUModelLen),
	} {
		if got := protocol.CPUModel(in); got != want {
			t.Errorf("CPUModel(%q) = %q, want %q", in, got, want)
		}
	}
	for in, want := range map[string]string{
		"node":                   "node",
		"kworker/0:1":            "kworker/0:1",
		"Web Content":            "Web Content",
		"\x00\x07":               "",
		strings.Repeat("y", 100): strings.Repeat("y", protocol.MaxProcessNameLen),
	} {
		if got := protocol.ProcessName(in); got != want {
			t.Errorf("ProcessName(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestTheCPUReadingsValidate(t *testing.T) {
	ok := protocol.MachineReadings{
		CPUModel: "AMD Ryzen 7 5800X", CPUPressureSomeAvg300: new(12.5), IOPressureSomeAvg300: new(0.4),
		PerformanceCores: new(8), EfficiencyCores: new(2), CPUThrottled: new(false),
		TopProcesses: []protocol.TopProcess{{Name: "node", CPUPct: 180}, {Name: "go", CPUPct: 95.5}, {Name: "chrome", CPUPct: 0}},
	}
	if err := ok.Validate(); err != nil {
		t.Fatal(err)
	}
	for name, bad := range map[string]func(*protocol.MachineReadings){
		"pressure over 100":   func(r *protocol.MachineReadings) { r.CPUPressureSomeAvg300 = new(101.0) },
		"model with a escape": func(r *protocol.MachineReadings) { r.CPUModel = "x\x1by" },
		"four processes": func(r *protocol.MachineReadings) {
			r.TopProcesses = append(r.TopProcesses, protocol.TopProcess{Name: "sh"})
		},
		"empty name":     func(r *protocol.MachineReadings) { r.TopProcesses[0].Name = "" },
		"long name":      func(r *protocol.MachineReadings) { r.TopProcesses[0].Name = strings.Repeat("n", 33) },
		"negative cpu":   func(r *protocol.MachineReadings) { r.TopProcesses[1].CPUPct = -1 },
		"negative cores": func(r *protocol.MachineReadings) { r.EfficiencyCores = new(-1) },
	} {
		r := ok
		r.TopProcesses = append([]protocol.TopProcess(nil), ok.TopProcesses...)
		bad(&r)
		if r.Validate() == nil {
			t.Errorf("%s: validates", name)
		}
	}
}

func TestCleanTopProcessesDropsOnlyTheBadEntries(t *testing.T) {
	r := protocol.MachineReadings{TopProcesses: []protocol.TopProcess{
		{Name: "node", CPUPct: 180},
		{Name: "huge", CPUPct: protocol.MaxProcessCPUPct + 1},
		{Name: "neg", CPUPct: -1},
		{Name: "nan", CPUPct: math.NaN()},
		{Name: "bad\x1b", CPUPct: 5},
		{Name: "go", CPUPct: 40},
	}}
	if !r.CleanTopProcesses() {
		t.Fatal("CleanTopProcesses dropped nothing")
	}
	want := []protocol.TopProcess{{Name: "node", CPUPct: 180}, {Name: "go", CPUPct: 40}}
	if !reflect.DeepEqual(r.TopProcesses, want) {
		t.Fatalf("TopProcesses = %+v, want %+v", r.TopProcesses, want)
	}
	if err := r.Validate(); err != nil {
		t.Fatal(err)
	}
	only := protocol.MachineReadings{TopProcesses: []protocol.TopProcess{{Name: "x", CPUPct: 1e9}}}
	only.CleanTopProcesses()
	if only.TopProcesses != nil {
		t.Fatalf("all bad left %+v", only.TopProcesses)
	}
}
