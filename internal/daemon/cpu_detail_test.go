package daemon

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/bkuberek/codeatc/internal/protocol"
)

// statLine is a /proc/<pid>/stat line with a short name, user and system ticks and a start time.
func statLine(pid int, name string, utime, stime, start uint64) string {
	rest := make([]string, 20)
	for i := range rest {
		rest[i] = "0"
	}
	rest[0], rest[11], rest[12], rest[19] = "S", fmt.Sprint(utime), fmt.Sprint(stime), fmt.Sprint(start)
	return fmt.Sprintf("%d (%s) %s\n", pid, name, strings.Join(rest, " "))
}

func putFile(t *testing.T, path, text string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestParsePidStatReadsANameWithSpacesAndParentheses(t *testing.T) {
	p, ok := parsePidStat(statLine(42, "Web (Content) x", 120, 30, 777))
	if !ok || p.name != "Web (Content) x" || p.ticks != 150 || p.start != 777 {
		t.Fatalf("parsePidStat = %+v %v", p, ok)
	}
	for _, bad := range []string{"", "42 node S 1 2", "42 (node) S 1 2 3"} {
		if _, ok := parsePidStat(bad); ok {
			t.Errorf("parsePidStat(%q) read a line it should refuse", bad)
		}
	}
}

func TestTopProcessesSumsANameAndKeepsTheThreeBusiest(t *testing.T) {
	prev := map[int]procTicks{
		1: {name: "node", ticks: 100, start: 10},
		2: {name: "node", ticks: 50, start: 11},
		3: {name: "go", ticks: 0, start: 12},
		4: {name: "idle", ticks: 5, start: 13},
		5: {name: "sh", ticks: 400, start: 14}, // reused below
	}
	cur := map[int]procTicks{
		1: {name: "node", ticks: 1100, start: 10}, // 1000 ticks
		2: {name: "node", ticks: 850, start: 11},  // 800 ticks
		3: {name: "go", ticks: 950, start: 12},    // 950 ticks
		4: {name: "idle", ticks: 5, start: 13},    // nothing
		5: {name: "sh", ticks: 30, start: 99},     // a new process on a reused pid
		6: {name: "chrome", ticks: 300, start: 50},
		7: {name: "\x1b[31mevil\x07", ticks: 200, start: 51},
		8: {name: "tiny", ticks: 5, start: 52}, // 0.5% of a thread
	}
	got := topProcesses(prev, cur, 10*time.Second)
	want := []protocol.TopProcess{{Name: "node", CPUPct: 180}, {Name: "go", CPUPct: 95}, {Name: "chrome", CPUPct: 30}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("topProcesses = %+v, want %+v", got, want)
	}
	if got := topProcesses(prev, cur, 0); got != nil {
		t.Fatalf("no time elapsed gave %+v", got)
	}
	if got := topProcesses(map[int]procTicks{1: {name: "evil\x1b", ticks: 0, start: 1}}, map[int]procTicks{1: {name: "evil\x1b", ticks: 500, start: 1}}, 10*time.Second); len(got) != 1 || got[0].Name != "evil" {
		t.Fatalf("a name with a control character = %+v", got)
	}
}

// A pid reused inside the interval is a new process: all its ticks since its start count, where the old process's
// ticks would have given nothing (and a delta from them would have been wrong).
func TestTopProcessesCountsAReusedPidFromItsStart(t *testing.T) {
	prev := map[int]procTicks{5: {name: "old", ticks: 9000, start: 10}}
	cur := map[int]procTicks{5: {name: "fresh", ticks: 400, start: 99}}
	got := topProcesses(prev, cur, 10*time.Second)
	if want := []protocol.TopProcess{{Name: "fresh", CPUPct: 40}}; !reflect.DeepEqual(got, want) {
		t.Fatalf("topProcesses = %+v, want %+v", got, want)
	}
}

// A pid the previous pass did not see counts only the ticks the interval can hold, whatever its lifetime total.
func TestTopProcessesBoundsAProcessNewToThePass(t *testing.T) {
	cur := map[int]procTicks{
		7: {name: "long", ticks: 5_000_000, start: 1}, // missed by the previous pass: 50000 s of CPU in 10 s is not real
		8: {name: "young", ticks: 300, start: 2},
	}
	got := topProcesses(map[int]procTicks{}, cur, 10*time.Second)
	want := []protocol.TopProcess{{Name: "long", CPUPct: 100}, {Name: "young", CPUPct: 30}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("topProcesses = %+v, want %+v", got, want)
	}
	// Many processes of one name each fit the interval, yet their sum can pass what a report may carry: it is dropped.
	many := map[int]procTicks{}
	for pid := 1; pid <= 5000; pid++ {
		many[pid] = procTicks{name: "fork", ticks: 1000, start: uint64(pid)}
	}
	if got := topProcesses(map[int]procTicks{}, many, 10*time.Second); got != nil {
		t.Fatalf("a sum above the bound gave %+v", got)
	}
}

func TestReadProcTicksReusesItsMapAndBuffer(t *testing.T) {
	proc := t.TempDir()
	putFile(t, filepath.Join(proc, "100", "stat"), statLine(100, "node", 10, 5, 3))
	var buf []byte
	first, err := readProcTicks(proc, nil, &buf)
	if err != nil || first[100].ticks != 15 {
		t.Fatalf("first = %+v %v", first, err)
	}
	putFile(t, filepath.Join(proc, "100", "stat"), statLine(100, "node", 20, 5, 3))
	if err := os.RemoveAll(filepath.Join(proc, "100")); err != nil {
		t.Fatal(err)
	}
	putFile(t, filepath.Join(proc, "200", "stat"), statLine(200, "go", 1, 1, 4))
	second, err := readProcTicks(proc, first, &buf)
	if err != nil || len(second) != 1 || second[200].ticks != 2 {
		t.Fatalf("second = %+v %v: the gone process must not linger in the reused map", second, err)
	}
}

func TestParseCPUInfoFindsTheModel(t *testing.T) {
	for text, want := range map[string]string{
		"processor\t: 0\nmodel name\t: AMD Ryzen 7 5800X 8-Core Processor\nprocessor\t: 1\nmodel name\t: other\n": "AMD Ryzen 7 5800X 8-Core Processor",
		"processor\t: 0\nBogoMIPS\t: 108.00\nHardware\t: BCM2835\nModel\t\t: Raspberry Pi 4 Model B\n":            "BCM2835",
		"processor\t: 0\nModel\t\t: Raspberry Pi 4 Model B\n":                                                     "Raspberry Pi 4 Model B",
		"processor\t: 0\n": "",
	} {
		if got := parseCPUInfo(text); got != want {
			t.Errorf("parseCPUInfo = %q, want %q", got, want)
		}
	}
}

// The detail of a fake /proc and /sys: the model once, the busiest names from the second read on, throttling when a
// counter went up, and nothing of a process's arguments.
func TestCPUDetailReadsAFakeProcAndSys(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("the process and throttle readings are Linux's")
	}
	proc, sys := t.TempDir(), t.TempDir()
	putFile(t, filepath.Join(proc, "cpuinfo"), "processor\t: 0\nmodel name\t: Example CPU 9000\n")
	putFile(t, filepath.Join(proc, "self"), "not a pid")
	putFile(t, filepath.Join(proc, "100", "stat"), statLine(100, "node", 100, 0, 5))
	putFile(t, filepath.Join(proc, "100", "cmdline"), "node\x00--prompt\x00do the secret thing\x00")
	putFile(t, filepath.Join(proc, "200", "stat"), statLine(200, "codex", 0, 0, 6))
	throttle := filepath.Join(sys, "devices", "system", "cpu", "cpu0", "thermal_throttle")
	putFile(t, filepath.Join(throttle, "core_throttle_count"), "7\n")
	putFile(t, filepath.Join(throttle, "package_throttle_count"), "1\n")
	now := time.Unix(1_800_000_000, 0)
	d := &cpuDetail{Proc: proc, Sys: sys, Now: func() time.Time { return now }}

	var first protocol.MachineReadings
	d.read(context.Background(), &first)
	if first.CPUModel != "Example CPU 9000" || first.TopProcesses != nil || first.CPUThrottled != nil || first.PerformanceCores != nil {
		t.Fatalf("first read = %+v: the model, and nothing to compare yet", first)
	}

	putFile(t, filepath.Join(proc, "100", "stat"), statLine(100, "node", 600, 400, 5))
	putFile(t, filepath.Join(proc, "200", "stat"), statLine(200, "codex", 300, 0, 6))
	putFile(t, filepath.Join(proc, "cpuinfo"), "model name\t: changed\n")
	now = now.Add(10 * time.Second)
	var second protocol.MachineReadings
	d.read(context.Background(), &second)
	want := []protocol.TopProcess{{Name: "node", CPUPct: 90}, {Name: "codex", CPUPct: 30}}
	if second.CPUModel != "Example CPU 9000" || !reflect.DeepEqual(second.TopProcesses, want) || second.CPUThrottled == nil || *second.CPUThrottled {
		t.Fatalf("second read = %+v, top %+v: the model read once, the busiest names, not throttled", second, second.TopProcesses)
	}
	if err := second.Validate(); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(fmt.Sprintf("%+v", second), "secret") || strings.Contains(fmt.Sprintf("%+v", second), "prompt") {
		t.Fatal("a process's arguments reached the readings")
	}

	putFile(t, filepath.Join(throttle, "core_throttle_count"), "9\n")
	now = now.Add(10 * time.Second)
	var third protocol.MachineReadings
	d.read(context.Background(), &third)
	if third.CPUThrottled == nil || !*third.CPUThrottled || third.TopProcesses != nil {
		t.Fatalf("third read = %+v: throttled, and no process used CPU", third)
	}

	if err := os.RemoveAll(filepath.Join(sys, "devices")); err != nil {
		t.Fatal(err)
	}
	var fourth protocol.MachineReadings
	d.read(context.Background(), &fourth)
	if fourth.CPUThrottled != nil {
		t.Fatalf("fourth read = %+v: a system without counters says nothing", fourth)
	}
}
