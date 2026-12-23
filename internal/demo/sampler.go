package demo

import (
	"context"
	"math"
	"time"

	"github.com/bkuberek/codeatc/internal/daemon"
	"github.com/bkuberek/codeatc/internal/protocol"
)

// sampler measures an invented machine (demo.md, "Machines"): its load and memory follow its usual share, a slow
// wave of the time of day and a quicker one, and rise with the sessions that work on it. It reads nothing of the
// host.
type sampler struct {
	m       Machine
	home    string
	working func() int
}

func (s sampler) Sample(context.Context) (daemon.Sample, error) {
	return sampleAt(s.m, s.home, time.Now(), s.working()), nil
}

// sampleAt is the machine's measure at a time with n sessions working, which the seed's history uses too.
func sampleAt(m Machine, home string, at time.Time, working int) daemon.Sample {
	hours := float64(at.Unix()%86_400) / 3600
	phase := float64(len(m.Name)) * 0.7
	wave := 0.5 + 0.5*math.Sin((hours-9)/24*2*math.Pi+phase)
	quick := 0.5 + 0.5*math.Sin(float64(at.Unix())/97+phase)
	share := m.Load*(0.6+0.5*wave) + 0.08*quick + 0.09*float64(working)
	cores := float64(m.Cores)
	load1 := math.Round(cores*share*100) / 100
	total := int64(m.MemoryGiB) << 30
	used := min(0.97, m.Memory*(0.85+0.2*wave)+0.03*float64(working))
	available := int64(float64(total) * (1 - used))
	pressure := protocol.PressureNormal
	if used > 0.85 {
		pressure = protocol.PressureWarn
	}
	disk := int64(m.DiskGiB) << 30
	return daemon.Sample{
		Cores: m.Cores,
		Load: protocol.MachineLoad{
			Load1: load1, Load5: math.Round(load1*0.9*100) / 100, Load15: math.Round(load1*0.8*100) / 100,
			MemoryTotalBytes: total, MemoryAvailableBytes: available, MemoryPressure: pressure,
		},
		Volumes: []protocol.Volume{{Path: home, Roles: []string{"home", "worktrees"}, FreeBytes: disk / 100 * 58, TotalBytes: disk}},
	}
}
