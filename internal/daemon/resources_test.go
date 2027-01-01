package daemon

import (
	"context"
	"encoding/binary"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strconv"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bkuberek/codeatc/internal/protocol"
)

// fixture reads a file of testdata/resources.
func fixture(t *testing.T, name string) string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("testdata", "resources", name))
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

func TestParseMeminfoWithSwap(t *testing.T) {
	info, err := parseMeminfo(fixture(t, "linux/meminfo.txt"))
	if err != nil || info.Total != 65890424*1024 || info.Available != 41231684*1024 {
		t.Fatalf("parseMeminfo = %+v %v", info, err)
	}
	if !info.HasSwap || info.SwapTotal != 8388604*1024 || info.SwapTotal-info.SwapFree != 262144*1024 {
		t.Fatalf("swap = %+v", info)
	}
	for _, bad := range []string{"", "MemTotal: 5 kB\n", "MemAvailable: 5 kB\n"} {
		if _, err := parseMeminfo(bad); err == nil {
			t.Errorf("parseMeminfo(%q) accepted a file with no total or no available", bad)
		}
	}
}

func TestParseMeminfoWithoutSwap(t *testing.T) {
	info, err := parseMeminfo(fixture(t, "linux/meminfo-noswap.txt"))
	if err != nil || !info.HasSwap || info.SwapTotal != 0 || info.SwapFree != 0 {
		t.Fatalf("a machine with no swap is a measurement of zero: %+v %v", info, err)
	}
	info, err = parseMeminfo("MemTotal: 5 kB\nMemAvailable: 4 kB\n")
	if err != nil || info.HasSwap {
		t.Fatalf("a file with no swap lines has no swap reading: %+v %v", info, err)
	}
}

func TestParseProcStatAndTheCPUShare(t *testing.T) {
	first, err := parseProcStat(fixture(t, "linux/proc-stat-1.txt"))
	if err != nil || first != (cpuTimes{busy: 1500, total: 10000}) {
		t.Fatalf("first = %+v %v", first, err)
	}
	second, err := parseProcStat(fixture(t, "linux/proc-stat-2.txt"))
	if err != nil || second != (cpuTimes{busy: 2400, total: 11800}) {
		t.Fatalf("second = %+v %v", second, err)
	}
	if share, ok := cpuShare(first, second); !ok || share != 50.0 {
		t.Fatalf("share = %v %v, want 50.0", share, ok)
	}
	if _, ok := cpuShare(second, second); ok {
		t.Error("a total that did not move gave a share")
	}
	if _, ok := cpuShare(second, first); ok {
		t.Error("counters that went backwards gave a share")
	}
	for _, bad := range []string{"", "cpu0 1 2 3 4\n", "cpu  1 2\n", "cpu  a b c d\n"} {
		if _, err := parseProcStat(bad); err == nil {
			t.Errorf("parseProcStat(%q) parsed", bad)
		}
	}
	var state cpuState
	if got := state.step(first); got != nil {
		t.Errorf("the first reading gave a share: %v", *got)
	}
	if got := state.step(second); got == nil || *got != 50.0 {
		t.Errorf("the second reading gave %v, want 50.0", got)
	}
	if got := state.step(second); got != nil {
		t.Errorf("a reading that did not move gave %v", *got)
	}
}

func TestParsePressureReadsSomeNotFull(t *testing.T) {
	for name, want := range map[string]pressureSome{
		"linux/pressure-cpu.txt":       {Avg10: 2.1, Avg60: 1.8, Avg300: 1, HasAvg300: true},
		"linux/pressure-memory.txt":    {Avg10: 0, Avg60: 0.1, Avg300: 0.05, HasAvg300: true},
		"linux/pressure-io.txt":        {Avg10: 0.4, Avg60: 0.6, Avg300: 0.5, HasAvg300: true},
		"linux/pressure-no-avg300.txt": {Avg10: 3, Avg60: 2},
	} {
		if got, err := parsePressure(fixture(t, name)); err != nil || got != want {
			t.Errorf("parsePressure(%s) = %+v %v, want %+v: the line that counts is some, not full", name, got, err, want)
		}
	}
	for _, bad := range []string{"nothing here", "some avg10=1.00 total=5\n", "full avg10=1.00 avg60=1.00\n", "some avg10=x avg60=1\n"} {
		if _, err := parsePressure(bad); err == nil {
			t.Errorf("parsePressure(%q) parsed", bad)
		}
	}
}

func TestPressureLevels(t *testing.T) {
	// Below 10 is normal, 10 to 40 is warn, above 40 is critical.
	for avg, want := range map[float64]string{
		0: protocol.PressureNormal, 9.99: protocol.PressureNormal, 10: protocol.PressureWarn, 40: protocol.PressureWarn,
		40.01: protocol.PressureCritical, 100: protocol.PressureCritical,
	} {
		if got := pressureLevel(avg); got != want {
			t.Errorf("pressureLevel(%v) = %s, want %s", avg, got, want)
		}
	}
	for level, want := range map[uint32]string{1: protocol.PressureNormal, 2: protocol.PressureWarn, 4: protocol.PressureCritical, 3: protocol.PressureUnknown, 0: protocol.PressureUnknown} {
		if got := pressureOfLevel(level); got != want {
			t.Errorf("pressureOfLevel(%d) = %s, want %s", level, got, want)
		}
	}
}

func TestParseLoadavg(t *testing.T) {
	l1, l5, l15, err := parseLoadavg("2.40 1.90 1.50 3/1234 56789\n")
	if err != nil || l1 != 2.4 || l5 != 1.9 || l15 != 1.5 {
		t.Fatalf("parseLoadavg = %v %v %v %v", l1, l5, l15, err)
	}
	for _, bad := range []string{"", "1 2", "a b c"} {
		if _, _, _, err := parseLoadavg(bad); err == nil {
			t.Errorf("parseLoadavg(%q) parsed", bad)
		}
	}
}

func TestDecodeLoadavgOfMacOS(t *testing.T) {
	// struct loadavg { fixpt_t ldavg[3]; long fscale; }: scale 2048, loads 1.5, 0.5 and 2.0.
	raw := make([]byte, 24)
	binary.NativeEndian.PutUint32(raw[0:], 3072)
	binary.NativeEndian.PutUint32(raw[4:], 1024)
	binary.NativeEndian.PutUint32(raw[8:], 4096)
	binary.NativeEndian.PutUint64(raw[16:], 2048)
	l1, l5, l15, err := decodeLoadavg(raw)
	if err != nil || l1 != 1.5 || l5 != 0.5 || l15 != 2.0 {
		t.Fatalf("decodeLoadavg = %v %v %v %v", l1, l5, l15, err)
	}
	if _, _, _, err := decodeLoadavg(raw[:10]); err == nil {
		t.Fatal("a short vm.loadavg parsed")
	}
	binary.NativeEndian.PutUint64(raw[16:], 0)
	if _, _, _, err := decodeLoadavg(raw); err == nil {
		t.Fatal("a vm.loadavg with no scale parsed")
	}
}

func TestParseVMStat(t *testing.T) {
	const sample = `Mach Virtual Memory Statistics: (page size of 16384 bytes)
Pages free:                               12345.
Pages active:                            200000.
Pages inactive:                          100000.
Pages speculative:                         5000.
Pages purgeable:                           7000.
`
	available, err := parseVMStat(sample)
	if err != nil || available != (12345+100000+5000)*16384 {
		t.Fatalf("parseVMStat = %d %v: free, inactive and speculative pages are available", available, err)
	}
	for _, bad := range []string{"", "Pages free: 5.\n", "Mach Virtual Memory Statistics: (page size of 16384 bytes)\n"} {
		if _, err := parseVMStat(bad); err == nil {
			t.Errorf("parseVMStat(%q) parsed", bad)
		}
	}
}

func TestCapacity(t *testing.T) {
	healthy := func() Sample {
		return Sample{
			Load:    protocol.MachineLoad{MemoryTotalBytes: 32 << 30, MemoryAvailableBytes: 16 << 30, MemoryPressure: protocol.PressureNormal},
			Volumes: []protocol.Volume{{Roles: []string{"home", "worktrees"}, FreeBytes: 200 << 30}},
		}
	}
	tests := []struct {
		name   string
		change func(*Sample)
		tmux   bool
		want   []string
	}{
		{"healthy", func(*Sample) {}, true, []string{}},
		{"memory below 4 GiB", func(s *Sample) { s.Load.MemoryAvailableBytes = 4<<30 - 1 }, true, []string{protocol.ReasonMemoryLow}},
		{"memory at 4 GiB", func(s *Sample) { s.Load.MemoryAvailableBytes = 4 << 30 }, true, []string{}},
		{"critical pressure", func(s *Sample) { s.Load.MemoryPressure = protocol.PressureCritical }, true, []string{protocol.ReasonMemoryPressure}},
		{"warn pressure is no reason", func(s *Sample) { s.Load.MemoryPressure = protocol.PressureWarn }, true, []string{}},
		{"home volume below 10 GiB", func(s *Sample) { s.Volumes[0].FreeBytes = 10<<30 - 1 }, true, []string{protocol.ReasonDiskLow}},
		{"another volume that is full", func(s *Sample) {
			s.Volumes = append(s.Volumes, protocol.Volume{Roles: []string{"worktrees"}, FreeBytes: 1})
		}, true, []string{}},
		{"no tmux", func(*Sample) {}, false, []string{protocol.ReasonTmuxMissing}},
		{"memory that could not be read", func(s *Sample) { s.Load = protocol.MachineLoad{MemoryPressure: protocol.PressureUnknown} }, true, []string{}},
		{"everything", func(s *Sample) {
			s.Load.MemoryAvailableBytes, s.Load.MemoryPressure, s.Volumes[0].FreeBytes = 1, protocol.PressureCritical, 1
		}, false, []string{protocol.ReasonMemoryLow, protocol.ReasonMemoryPressure, protocol.ReasonDiskLow, protocol.ReasonTmuxMissing}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			sample := healthy()
			tt.change(&sample)
			got := Capacity(sample, tt.tmux)
			if !slices.Equal(got.Reasons, tt.want) || got.Available != (len(tt.want) == 0) {
				t.Fatalf("capacity = %+v, want reasons %v", got, tt.want)
			}
			report := protocol.ResourceReport{Machine: protocol.MachineReport{MachineLoad: sample.Load}, Capacity: got}
			if err := report.Validate(); err != nil {
				t.Fatalf("the report does not validate: %v", err)
			}
		})
	}
}

func TestParseUptime(t *testing.T) {
	if uptimeMs, err := parseUptime(fixture(t, "linux/uptime.txt")); err != nil || uptimeMs != 1036800250 {
		t.Fatalf("parseUptime = %d %v", uptimeMs, err)
	}
	for _, bad := range []string{"", "abc 1", "-5 1"} {
		if _, err := parseUptime(bad); err == nil {
			t.Errorf("parseUptime(%q) parsed", bad)
		}
	}
}

// reading is a Mach tick source that always gives ticks.
func reading(ticks machCPUTicks) func() (machCPUTicks, error) {
	return func() (machCPUTicks, error) { return ticks, nil }
}

// share steps the state with ticks and fails the test on an error.
func share(t *testing.T, state *cpuState, ticks machCPUTicks) *float64 {
	t.Helper()
	got, err := state.stepMach(reading(ticks))
	if err != nil {
		t.Fatalf("stepMach: %v", err)
	}
	return got
}

func TestMachCPUTicksAndTheShare(t *testing.T) {
	// user, system, idle, nice.
	first := machCPUTicks{1000, 500, 8000, 100}
	if busy, total := first.times(); busy != 1600 || total != 9600 {
		t.Fatalf("times = %d %d, want 1600 9600", busy, total)
	}
	// 300 busy ticks (200 user, 50 system, 50 nice) and 300 idle.
	second := machCPUTicks{1200, 550, 8300, 150}
	var state cpuState
	if got := share(t, &state, first); got != nil {
		t.Errorf("the first reading gave a share: %v", *got)
	}
	if got := share(t, &state, second); got == nil || *got != 50.0 {
		t.Errorf("the second reading gave %v, want 50.0", got)
	}
	if got := share(t, &state, second); got != nil {
		t.Errorf("a reading that did not move gave %v", *got)
	}

	// Each counter is a natural_t and wraps at 2^32: user and idle wrap between these two readings.
	const wrap = 1 << 32
	before := machCPUTicks{wrap - 100, 50, wrap - 10, 0}
	after := machCPUTicks{50, 100, 290, 0} // 150 user, 50 system, 300 idle
	state = cpuState{}
	share(t, &state, before)
	if got := share(t, &state, after); got == nil || *got != 40.0 {
		t.Errorf("across a wrap the share is %v, want 40.0", got)
	}
	// The sums wrap too: busy and total near 2^32 before, small after.
	before, after = machCPUTicks{wrap / 2, wrap/2 - 10, wrap - 1, 0}, machCPUTicks{wrap / 2, wrap/2 + 90, 99, 0}
	state = cpuState{}
	share(t, &state, before)
	if got := share(t, &state, after); got == nil || *got != 50.0 {
		t.Errorf("across a wrap of the sums the share is %v, want 50.0", got)
	}
	if carry32(wrap-1, 4) != wrap+4 || carry32(7, 9) != 9 || carry32(3*wrap+5, 5) != 3*wrap+5 {
		t.Error("carry32 does not carry a 32-bit counter on")
	}
}

func TestAFailedMachReadingStoresNothing(t *testing.T) {
	var state cpuState
	share(t, &state, machCPUTicks{1000, 500, 8000, 100})
	failure := errors.New("host_statistics: kern_return_t 5")
	got, err := state.stepMach(func() (machCPUTicks, error) { return machCPUTicks{9, 9, 9, 9}, failure })
	if got != nil || !errors.Is(err, failure) {
		t.Fatalf("a failed reading = %v, %v; want no share and its error", got, err)
	}
	if got := share(t, &state, machCPUTicks{1200, 550, 8300, 150}); got == nil || *got != 50.0 {
		t.Fatalf("the reading after a failure gave %v, want 50.0 against the reading before it", got)
	}
}

func TestMachTicksAreReadUnderTheStatesLock(t *testing.T) {
	var state cpuState
	held := false
	_, err := state.stepMach(func() (machCPUTicks, error) {
		if state.mu.TryLock() {
			state.mu.Unlock()
		} else {
			held = true
		}
		return machCPUTicks{1, 1, 1, 1}, nil
	})
	if err != nil || !held {
		t.Fatalf("held = %v, err = %v: the ticks must be read with the state locked, so readings are stored in the order they were taken", held, err)
	}
}

func TestConcurrentMachReadingsAreStoredInTheOrderTaken(t *testing.T) {
	// Each reading moves 5 busy and 5 idle ticks past the one before it, so every share is 50%. The source yields
	// between taking a reading and returning it, which is where a reading taken outside the state's lock would be
	// overtaken. An older reading stored after a newer one looks like a wrap of every counter: a share of 100%.
	// The readings start so that the counters and their sum wrap at 2^32 halfway through.
	const workers, perWorker = 32, 200
	var n atomic.Uint64
	n.Store((1<<32)/5 - workers*perWorker/2)
	source := func() (machCPUTicks, error) {
		v := n.Add(1)
		runtime.Gosched()
		return machCPUTicks{uint32(5 * v), 0, uint32(5 * v), 0}, nil
	}
	var state cpuState
	var firsts atomic.Int32
	shares := make(chan float64, workers*perWorker)
	done := make(chan struct{})
	for range workers {
		go func() {
			defer func() { done <- struct{}{} }()
			for range perWorker {
				got, err := state.stepMach(source)
				if err != nil {
					t.Errorf("stepMach: %v", err)
					return
				}
				if got == nil {
					firsts.Add(1)
					continue
				}
				shares <- *got
			}
		}()
	}
	for range workers {
		<-done
	}
	close(shares)
	if firsts.Load() != 1 {
		t.Errorf("%d readings gave no share; only the first may", firsts.Load())
	}
	bad := 0
	for s := range shares {
		if s != 50.0 {
			bad++
		}
	}
	if bad > 0 {
		t.Fatalf("%d of %d shares were not 50%%: readings were stored out of the order they were taken", bad, workers*perWorker-1)
	}
}

func TestDecodeSwapUsage(t *testing.T) {
	// struct xsw_usage: total, avail and used as uint64, then the page size and the encryption flag.
	raw := make([]byte, 32)
	binary.NativeEndian.PutUint64(raw[0:], 8<<30)
	binary.NativeEndian.PutUint64(raw[8:], 6<<30)
	binary.NativeEndian.PutUint64(raw[16:], 2<<30)
	binary.NativeEndian.PutUint32(raw[24:], 16384)
	total, used, err := decodeSwapUsage(raw)
	if err != nil || total != 8<<30 || used != 2<<30 {
		t.Fatalf("decodeSwapUsage = %d %d %v", total, used, err)
	}
	if _, _, err := decodeSwapUsage(raw[:10]); err == nil {
		t.Fatal("a short vm.swapusage parsed")
	}
}

func TestVolumeCandidates(t *testing.T) {
	home := t.TempDir()
	worktrees := filepath.Join(home, "development", ".worktrees")
	paths := func(cands []volumeCandidate) []string {
		var out []string
		for _, c := range cands {
			out = append(out, c.role+":"+c.path)
		}
		return out
	}
	roots := []string{"/srv/src/example-repo", "relative/path", "/srv/src/example-repo", "/srv/other"}

	// No worktree root and no development directory: the home stands in.
	got := paths(volumeCandidates(home, worktrees, roots))
	want := []string{"home:" + home, "worktrees:" + home, "projects:/srv/src/example-repo", "projects:/srv/other"}
	if !slices.Equal(got, want) {
		t.Fatalf("candidates = %v, want %v", got, want)
	}
	// The nearest existing parent stands in for a worktree root that is not there yet.
	if err := os.MkdirAll(filepath.Join(home, "development"), 0o755); err != nil {
		t.Fatal(err)
	}
	if got := volumeCandidates(home, worktrees, nil); got[1].path != filepath.Join(home, "development") {
		t.Fatalf("worktrees candidate = %+v", got[1])
	}
	if err := os.MkdirAll(worktrees, 0o755); err != nil {
		t.Fatal(err)
	}
	if got := volumeCandidates(home, worktrees, nil); got[1].path != worktrees {
		t.Fatalf("worktrees candidate = %+v", got[1])
	}
	// At most 64 distinct registry paths.
	var many []string
	for i := range 100 {
		many = append(many, "/srv/src/r"+strconv.Itoa(i))
	}
	if got := volumeCandidates(home, worktrees, many); len(got) != 2+maxRootPaths {
		t.Fatalf("%d candidates, want %d", len(got), 2+maxRootPaths)
	}
}

func TestProjectRoots(t *testing.T) {
	projects := []protocol.ProjectRef{
		{CheckoutPath: "/srv/src/a", Repositories: []protocol.RepositoryRef{{CheckoutPath: "/srv/src/a-web"}, {CheckoutPath: ""}},
			Folders: []protocol.FolderPlace{{Path: "/srv/docs"}, {Path: ""}}},
		{CheckoutPath: ""},
		{CheckoutPath: "/srv/src/b"},
	}
	want := []string{"/srv/src/a", "/srv/src/a-web", "/srv/docs", "/srv/src/b"}
	if got := projectRoots(projects); !slices.Equal(got, want) {
		t.Fatalf("projectRoots = %v, want %v", got, want)
	}
	if got := projectRoots(nil); len(got) != 0 {
		t.Fatalf("projectRoots(nil) = %v", got)
	}
}

func TestVolumesOfOneDeviceIsOneVolume(t *testing.T) {
	home := t.TempDir()
	worktrees := filepath.Join(home, "development", ".worktrees")
	checkout := filepath.Join(home, "src", "a")
	for _, dir := range []string{worktrees, checkout} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	volumes, err := volumesOf(volumeCandidates(home, worktrees, []string{checkout}), systemProbe{})
	if err != nil || len(volumes) != 1 {
		t.Fatalf("volumes = %+v (%v)", volumes, err)
	}
	want := []string{protocol.VolumeRoleHome, protocol.VolumeRoleWorktrees, protocol.VolumeRoleProjects}
	if !slices.Equal(volumes[0].Roles, want) || volumes[0].Path != home || volumes[0].TotalBytes <= 0 || volumes[0].FreeBytes <= 0 {
		t.Fatalf("volume = %+v", volumes[0])
	}
}

// fakeProbe maps paths to devices; a path it does not know does not exist.
type fakeProbe map[string]uint64

func (f fakeProbe) Device(path string) (uint64, error) {
	if dev, ok := f[path]; ok {
		return dev, nil
	}
	return 0, os.ErrNotExist
}

func (f fakeProbe) Space(path string) (free, total int64, err error) {
	return 100 + int64(f[path]), 1000, nil
}

func TestVolumesOfFakeProbe(t *testing.T) {
	cands := []volumeCandidate{
		{"/home/user", protocol.VolumeRoleHome},
		{"/home/user/development/.worktrees", protocol.VolumeRoleWorktrees},
		{"/mnt/src", protocol.VolumeRoleProjects},
		{"/mnt/missing", protocol.VolumeRoleProjects},
		{"/home/user/src/a", protocol.VolumeRoleProjects},
	}
	probe := fakeProbe{"/home/user": 1, "/home/user/development/.worktrees": 1, "/mnt/src": 2, "/home/user/src/a": 1}
	volumes, err := volumesOf(cands, probe)
	if err != nil || len(volumes) != 2 {
		t.Fatalf("volumes = %+v (%v)", volumes, err)
	}
	if v := volumes[0]; v.Path != "/home/user" || !slices.Equal(v.Roles, []string{"home", "worktrees", "projects"}) || v.FreeBytes != 101 || v.TotalBytes != 1000 {
		t.Errorf("first volume = %+v", v)
	}
	if v := volumes[1]; v.Path != "/mnt/src" || !slices.Equal(v.Roles, []string{"projects"}) {
		t.Errorf("second volume = %+v: another device is another volume, in order", v)
	}

	// Ten devices make eight volumes; a path on a known device still adds its role.
	cands, probe = []volumeCandidate{{"/d0", protocol.VolumeRoleHome}}, fakeProbe{"/d0": 0}
	for i := 1; i < 10; i++ {
		path := "/d" + strconv.Itoa(i)
		cands = append(cands, volumeCandidate{path, protocol.VolumeRoleProjects})
		probe[path] = uint64(i)
	}
	if volumes, err = volumesOf(cands, probe); err != nil || len(volumes) != protocol.MaxVolumes {
		t.Fatalf("%d volumes (%v), want %d", len(volumes), err, protocol.MaxVolumes)
	}

	if _, err := volumesOf([]volumeCandidate{{"/home/user", protocol.VolumeRoleHome}}, fakeProbe{}); err == nil {
		t.Fatal("a home directory that is not there gave a volume")
	}
	if _, err := volumesOf(nil, fakeProbe{}); err == nil {
		t.Fatal("no candidate gave a volume")
	}
}

func TestDiskStepDeadline(t *testing.T) {
	var step diskStep
	release := make(chan struct{})
	started := make(chan struct{}, 4)
	var calls atomic.Int32
	volumes := []protocol.Volume{{Path: "/home/user", Roles: []string{"home"}, FreeBytes: 1, TotalBytes: 2}}
	fn := func() ([]protocol.Volume, error) {
		calls.Add(1)
		started <- struct{}{}
		<-release
		return volumes, nil
	}
	got, err := step.measure(50*time.Millisecond, fn)
	if err != nil || got != nil {
		t.Fatalf("a measure that is late gave %v (%v), want the last stored volumes: none", got, err)
	}
	<-started
	if got, err := step.measure(50*time.Millisecond, fn); err != nil || got != nil || calls.Load() != 1 {
		t.Fatalf("a second measure while the first blocks gave %v (%v) after %d calls, want none and one", got, err, calls.Load())
	}
	close(release)
	// The late run stores its volumes when it returns; the next measure runs fn again.
	deadline := time.Now().Add(5 * time.Second)
	for {
		got, err = step.measure(time.Second, fn)
		if calls.Load() == 2 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the late run never finished")
		}
		time.Sleep(5 * time.Millisecond)
	}
	if err != nil || !reflect.DeepEqual(got, volumes) {
		t.Fatalf("measure = %v (%v), want %v", got, err, volumes)
	}
}

func TestSystemSamplerReadsThisMachine(t *testing.T) {
	home := t.TempDir()
	sampler := NewSystemSampler(home)
	sample, err := sampler.Sample(context.Background())
	if err != nil {
		t.Fatalf("sample: %v", err)
	}
	if sample.Cores != runtime.NumCPU() {
		t.Errorf("cores = %d", sample.Cores)
	}
	if sample.Load.MemoryTotalBytes < 1<<28 || sample.Load.MemoryAvailableBytes <= 0 || sample.Load.MemoryAvailableBytes > sample.Load.MemoryTotalBytes {
		t.Errorf("memory = %d of %d bytes", sample.Load.MemoryAvailableBytes, sample.Load.MemoryTotalBytes)
	}
	if sample.Load.Load1 < 0 || sample.Load.Load5 < 0 || sample.Load.Load15 < 0 {
		t.Errorf("load = %+v", sample.Load)
	}
	switch sample.Load.MemoryPressure {
	case protocol.PressureNormal, protocol.PressureWarn, protocol.PressureCritical, protocol.PressureUnknown:
	default:
		t.Errorf("pressure = %q", sample.Load.MemoryPressure)
	}
	if runtime.GOOS == "darwin" && (sample.Load.MemoryPressureSomeAvg10 != nil || sample.Readings.CPUPressureSomeAvg60 != nil ||
		sample.Readings.IOPressureSomeAvg60 != nil || sample.Readings.MemoryPressureSomeAvg60 != nil) {
		t.Error("macOS reports only the level, never some avg")
	}
	if runtime.GOOS == "linux" {
		if sample.Readings.UptimeMs == nil || *sample.Readings.UptimeMs <= 0 {
			t.Errorf("uptime = %v", sample.Readings.UptimeMs)
		}
		if sample.Readings.SwapTotalBytes == nil || sample.Readings.SwapUsedBytes == nil {
			t.Errorf("swap = %v of %v", sample.Readings.SwapUsedBytes, sample.Readings.SwapTotalBytes)
		}
	}
	if runtime.GOOS == "linux" || runtime.GOOS == "darwin" {
		if sample.Readings.CPUUsedPct != nil {
			t.Error("the first sample has no earlier measurement to compare with")
		}
		// macOS counts the ticks of an idle core when the core wakes, so the total can stand still for a second.
		for deadline := time.Now().Add(5 * time.Second); ; {
			time.Sleep(20 * time.Millisecond)
			next, err := sampler.Sample(context.Background())
			if err != nil {
				t.Fatalf("next sample: %v", err)
			}
			if cpu := next.Readings.CPUUsedPct; cpu != nil {
				if *cpu < 0 || *cpu > 100 {
					t.Errorf("cpu = %v", *cpu)
				}
				break
			}
			if time.Now().After(deadline) {
				t.Fatal("no CPU share in 5 seconds")
			}
		}
	}
	if len(sample.Volumes) == 0 {
		t.Fatal("no volume")
	}
	if v := sample.Volumes[0]; v.Path != home || !slices.Contains(v.Roles, protocol.VolumeRoleHome) || !slices.Contains(v.Roles, protocol.VolumeRoleWorktrees) {
		t.Errorf("volume = %+v", v)
	}
	report := protocol.ResourceReport{Machine: protocol.MachineReport{Cores: sample.Cores, MachineLoad: sample.Load, MachineReadings: sample.Readings, Volumes: sample.Volumes}, Capacity: Capacity(sample, true)}
	if err := report.Validate(); err != nil {
		t.Fatalf("a real sample makes an invalid report: %v", err)
	}
	if _, err := os.Stat(home); err != nil {
		t.Fatal(err)
	}
}

func TestTheSamplerLooksAtTheRegistry(t *testing.T) {
	home := t.TempDir()
	checkout := filepath.Join(t.TempDir(), "example-repo")
	if err := os.MkdirAll(checkout, 0o755); err != nil {
		t.Fatal(err)
	}
	sampler := NewSystemSampler(home)
	sampler.Roots = func() []string { return []string{checkout, "relative"} }
	sample, err := sampler.Sample(context.Background())
	if err != nil {
		t.Fatalf("sample: %v", err)
	}
	var roles []string
	for _, v := range sample.Volumes {
		roles = append(roles, v.Roles...)
	}
	if !slices.Contains(roles, protocol.VolumeRoleProjects) {
		t.Fatalf("volumes = %+v, want the checkout's volume with the role projects", sample.Volumes)
	}
}

func TestOSVersionNamesTheSystem(t *testing.T) {
	version := osVersion(context.Background())
	if runtime.GOOS == "darwin" && version == "" {
		t.Fatal("no macOS version")
	}
}
