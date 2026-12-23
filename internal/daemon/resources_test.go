package daemon

import (
	"context"
	"encoding/binary"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"testing"

	"github.com/bkuberek/codeatc/internal/protocol"
)

func TestParseMeminfo(t *testing.T) {
	const sample = "MemTotal:       65890424 kB\nMemFree:         1238528 kB\nMemAvailable:   41231684 kB\nBuffers:          210188 kB\n"
	total, available, err := parseMeminfo(sample)
	if err != nil || total != 65890424*1024 || available != 41231684*1024 {
		t.Fatalf("parseMeminfo = %d %d %v", total, available, err)
	}
	for _, bad := range []string{"", "MemTotal: 5 kB\n", "MemAvailable: 5 kB\n"} {
		if _, _, err := parseMeminfo(bad); err == nil {
			t.Errorf("parseMeminfo(%q) accepted a file with no total or no available", bad)
		}
	}
}

func TestParsePressureAndItsLevels(t *testing.T) {
	avg10, err := parsePressure("some avg10=12.34 avg60=3.00 avg300=1.00 total=5555\nfull avg10=99.00 avg60=0.00 avg300=0.00 total=1\n")
	if err != nil || avg10 != 12.34 {
		t.Fatalf("parsePressure = %v %v: the line that counts is some, not full", avg10, err)
	}
	if _, err := parsePressure("nothing here"); err == nil {
		t.Fatal("a file with no some line parsed")
	}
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

func TestVolumesOfPutsWorktreesOnTheHomeVolumeWhenTheyShareIt(t *testing.T) {
	home := t.TempDir()
	volumes, err := volumesOf(home, filepath.Join(home, "development"))
	if err != nil || len(volumes) != 1 {
		t.Fatalf("volumes = %+v (%v)", volumes, err)
	}
	if !slices.Equal(volumes[0].Roles, []string{"home", "worktrees"}) || volumes[0].Path != home || volumes[0].TotalBytes <= 0 || volumes[0].FreeBytes <= 0 {
		t.Fatalf("volume = %+v", volumes[0])
	}
	if _, err := volumesOf(filepath.Join(home, "missing"), home); err == nil {
		t.Fatal("a home directory that is not there gave a volume")
	}
}

func TestSystemSamplerReadsThisMachine(t *testing.T) {
	home := t.TempDir()
	sample, err := NewSystemSampler(home).Sample(context.Background())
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
	if runtime.GOOS == "darwin" && sample.Load.MemoryPressureSomeAvg10 != nil {
		t.Error("macOS reports only the level, never some avg10")
	}
	if len(sample.Volumes) == 0 {
		t.Fatal("no volume")
	}
	report := protocol.ResourceReport{Machine: protocol.MachineReport{Cores: sample.Cores, MachineLoad: sample.Load, Volumes: sample.Volumes}, Capacity: Capacity(sample, true)}
	if err := report.Validate(); err != nil {
		t.Fatalf("a real sample makes an invalid report: %v", err)
	}
	if _, err := os.Stat(home); err != nil {
		t.Fatal(err)
	}
}

func TestOSVersionNamesTheSystem(t *testing.T) {
	version := osVersion(context.Background())
	if runtime.GOOS == "darwin" && version == "" {
		t.Fatal("no macOS version")
	}
}
