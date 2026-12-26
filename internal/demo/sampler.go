package demo

import (
	"context"
	"math"
	"path/filepath"
	"time"

	"github.com/bkuberek/codeatc/internal/daemon"
	"github.com/bkuberek/codeatc/internal/protocol"
)

// sampler measures an invented machine (demo.md, "Machines"): its load and memory follow its usual share, a slow
// wave of the time of day and a quicker one, and rise with the sessions that work on it; its swap, pressures, disks and
// uptime follow its row of the scenario. It reads nothing of the host.
type sampler struct {
	m       Machine
	home    string
	boot    time.Time
	working func() int
}

func (s sampler) Sample(context.Context) (daemon.Sample, error) {
	return sampleAt(s.m, s.home, time.Now(), s.boot, s.working()), nil
}

const (
	// maxMemoryUsed is the most memory in use on any machine, so that no memory level reads warn.
	maxMemoryUsed = 0.84
	// maxCPUUsed is the most CPU use of any machine, in percent, so that no machine is busy for health.
	maxCPUUsed = 85
	// keepAvailableBytes is the memory a machine keeps available, so that a small machine still takes workers
	// (worker-protocol.md, "Heartbeat").
	keepAvailableBytes = 5 << 30
	// defaultDiskFree is the share of the home disk free when the machine's row says nothing.
	defaultDiskFree = 0.58
)

func round1(v float64) float64 { return math.Round(v*10) / 10 }
func round2(v float64) float64 { return math.Round(v*100) / 100 }

// sampleAt is the machine's measure at a time with n sessions working, which the seed's history uses too. boot is
// when the machine started.
func sampleAt(m Machine, home string, at, boot time.Time, working int) daemon.Sample {
	hours := float64(at.Unix()%86_400) / 3600
	phase := float64(len(m.Name)) * 0.7
	wave := 0.5 + 0.5*math.Sin((hours-9)/24*2*math.Pi+phase)
	quick := 0.5 + 0.5*math.Sin(float64(at.Unix())/97+phase)
	share := m.Load*(0.6+0.5*wave) + 0.08*quick + 0.09*float64(working)
	cores := float64(m.Cores)
	load1 := math.Round(cores*share*100) / 100
	total := int64(m.MemoryGiB) << 30
	used := min(maxMemoryUsed, m.Memory*(0.85+0.2*wave)+0.03*float64(working))
	if m.MemoryBand != [2]float64{} {
		used = m.MemoryBand[0] + (m.MemoryBand[1]-m.MemoryBand[0])*wave
	} else {
		used = min(used, 1-float64(keepAvailableBytes)/float64(total))
	}
	available := int64(float64(total) * (1 - used))
	sample := daemon.Sample{
		Cores: m.Cores,
		Load: protocol.MachineLoad{
			Load1: load1, Load5: math.Round(load1*0.9*100) / 100, Load15: math.Round(load1*0.8*100) / 100,
			MemoryTotalBytes: total, MemoryAvailableBytes: available, MemoryPressure: protocol.PressureNormal,
		},
	}
	readings := &sample.Readings
	cpu := min(maxCPUUsed, round1(100*share*0.8))
	readings.CPUUsedPct = &cpu
	if m.OS == "linux" {
		memory := round2(0.45 * quick)
		cpu10, cpu60 := round2(1+3*quick), round2(1+3*wave)
		io10, io60 := round2(0.5+1.5*quick), round2(0.5+1.5*wave)
		sample.Load.MemoryPressureSomeAvg10, readings.MemoryPressureSomeAvg60 = &memory, new(memory)
		readings.CPUPressureSomeAvg10, readings.CPUPressureSomeAvg60 = &cpu10, &cpu60
		readings.IOPressureSomeAvg10, readings.IOPressureSomeAvg60 = &io10, &io60
	}
	swapTotal := int64(m.SwapGiB * (1 << 30))
	swapUsed := int64(float64(swapTotal) * m.SwapUsed)
	readings.SwapTotalBytes, readings.SwapUsedBytes = &swapTotal, &swapUsed
	uptime := at.Sub(boot).Milliseconds()
	readings.UptimeMs = &uptime

	free := m.DiskFree
	if free == 0 {
		free = defaultDiskFree
	}
	disk := int64(m.DiskGiB) << 30
	homeVolume := protocol.Volume{
		Path: home, Roles: []string{protocol.VolumeRoleHome, protocol.VolumeRoleWorktrees, protocol.VolumeRoleProjects},
		FreeBytes: int64(float64(disk) * free), TotalBytes: disk,
	}
	sample.Volumes = []protocol.Volume{homeVolume}
	if m.SrcDiskGiB > 0 {
		src := int64(m.SrcDiskGiB) << 30
		sample.Volumes[0].Roles = []string{protocol.VolumeRoleHome, protocol.VolumeRoleWorktrees}
		sample.Volumes = append(sample.Volumes, protocol.Volume{
			Path: filepath.Join(home, "src"), Roles: []string{protocol.VolumeRoleProjects},
			FreeBytes: int64(float64(src) * m.SrcDiskFree), TotalBytes: src,
		})
	}
	return sample
}
