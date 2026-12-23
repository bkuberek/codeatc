package store

import (
	"encoding/json"
	"sort"
	"sync"

	"github.com/bkuberek/codeatc/internal/protocol"
)

// The resource ring (metrics.md, "Resource ring"): one sample per minute of each machine's load and memory for the
// last 24 hours, in console memory only, fed by the heartbeat reports the console accepts. It starts empty at every
// start, is not seeded from the checkpoint, and reads and writes nothing in the database.

// RingKeptMs is how long the ring keeps a sample.
const RingKeptMs = int64(24 * 60 * 60 * 1000)

// ringSlots is the number of minutes the ring holds.
const ringSlots = int(RingKeptMs / StepMinute)

// ResourceSample is one step of a machine's ring: a minute, or five of them.
type ResourceSample struct {
	// T is the start of the step, a UTC minute in epoch milliseconds.
	T                    int64
	Cores                int
	MemoryTotalBytes     int64
	Load1, Load5, Load15 float64
	// Load1Max is the largest load_1 of the step.
	Load1Max float64
	// MemoryAvailableBytes is the step's last value, MemoryAvailableMinBytes its smallest.
	MemoryAvailableBytes    int64
	MemoryAvailableMinBytes int64
	// MemoryPressure is the worst level of the step: normal, then warn, then critical (unknown below normal).
	MemoryPressure string
	// MemoryPressureSomeAvg10Max is the largest some avg10 of the step, nil when no report had one (macOS).
	MemoryPressureSomeAvg10Max *float64
	// SessionsRunningMax is the largest sessions_running of the step.
	SessionsRunningMax int
}

// pressureRank orders the pressure levels, worst last.
func pressureRank(level string) int {
	switch level {
	case protocol.PressureNormal:
		return 1
	case protocol.PressureWarn:
		return 2
	case protocol.PressureCritical:
		return 3
	}
	return 0
}

// merge folds a later sample of the same step into s: the last of the lasts, the largest of the largests, the
// smallest of the smallests and the worst pressure.
func (s *ResourceSample) merge(later ResourceSample) {
	s.Cores, s.MemoryTotalBytes = later.Cores, later.MemoryTotalBytes
	s.Load1, s.Load5, s.Load15 = later.Load1, later.Load5, later.Load15
	s.MemoryAvailableBytes = later.MemoryAvailableBytes
	s.Load1Max = max(s.Load1Max, later.Load1Max)
	s.MemoryAvailableMinBytes = min(s.MemoryAvailableMinBytes, later.MemoryAvailableMinBytes)
	if pressureRank(later.MemoryPressure) > pressureRank(s.MemoryPressure) {
		s.MemoryPressure = later.MemoryPressure
	}
	if later.MemoryPressureSomeAvg10Max != nil &&
		(s.MemoryPressureSomeAvg10Max == nil || *later.MemoryPressureSomeAvg10Max > *s.MemoryPressureSomeAvg10Max) {
		s.MemoryPressureSomeAvg10Max = new(*later.MemoryPressureSomeAvg10Max)
	}
	s.SessionsRunningMax = max(s.SessionsRunningMax, later.SessionsRunningMax)
}

// machineRing is one machine's minutes, indexed by minute modulo the ring's size.
type machineRing struct {
	slots  [ringSlots]ResourceSample
	newest int64 // the newest sample's minute, 0 with none
}

// ResourceRing holds the rings of every machine.
type ResourceRing struct {
	mu       sync.Mutex
	machines map[string]*machineRing
}

func newResourceRing() *ResourceRing { return &ResourceRing{machines: map[string]*machineRing{}} }

// add puts a report measured at the given time into its UTC minute. A report dated before the newest sample's
// minute changes nothing.
func (r *ResourceRing) add(machineID string, at int64, s ResourceSample) {
	minute := at / StepMinute * StepMinute
	s.T = minute
	r.mu.Lock()
	defer r.mu.Unlock()
	ring := r.machines[machineID]
	if ring == nil {
		ring = &machineRing{}
		r.machines[machineID] = ring
	}
	if minute < ring.newest {
		return
	}
	slot := &ring.slots[int(minute/StepMinute)%ringSlots]
	if slot.T == minute {
		slot.merge(s)
	} else {
		*slot = s
	}
	ring.newest = minute
}

// drop forgets a machine's ring.
func (r *ResourceRing) drop(machineID string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.machines, machineID)
}

// samples answers a machine's samples of the 24 hours before now, oldest first, at a step of one or five minutes.
func (r *ResourceRing) samples(machineID string, now, stepMs int64) []ResourceSample {
	r.mu.Lock()
	ring := r.machines[machineID]
	var minutes []ResourceSample
	if ring != nil {
		for _, s := range ring.slots {
			if s.T > 0 && s.T > now-RingKeptMs && s.T <= now {
				minutes = append(minutes, s)
			}
		}
	}
	r.mu.Unlock()
	sort.Slice(minutes, func(i, j int) bool { return minutes[i].T < minutes[j].T })
	if stepMs <= StepMinute {
		return minutes
	}
	var out []ResourceSample
	for _, s := range minutes {
		t := s.T / stepMs * stepMs
		if n := len(out); n > 0 && out[n-1].T == t {
			out[n-1].merge(s)
			continue
		}
		s.T = t
		out = append(out, s)
	}
	return out
}

// sampleOf reads the ring's sample from a heartbeat report, and says whether the report has a machine section.
func sampleOf(raw json.RawMessage) (ResourceSample, bool) {
	var rep struct {
		Machine         *protocol.MachineReport `json:"machine"`
		SessionsRunning int                     `json:"sessions_running"`
	}
	if err := json.Unmarshal(raw, &rep); err != nil || rep.Machine == nil {
		return ResourceSample{}, false
	}
	m := rep.Machine
	if m.Cores == 0 && m.MemoryTotalBytes == 0 {
		return ResourceSample{}, false
	}
	s := ResourceSample{
		Cores: m.Cores, MemoryTotalBytes: m.MemoryTotalBytes,
		Load1: m.Load1, Load5: m.Load5, Load15: m.Load15, Load1Max: m.Load1,
		MemoryAvailableBytes: m.MemoryAvailableBytes, MemoryAvailableMinBytes: m.MemoryAvailableBytes,
		MemoryPressure: m.MemoryPressure, SessionsRunningMax: rep.SessionsRunning,
	}
	if m.MemoryPressureSomeAvg10 != nil {
		s.MemoryPressureSomeAvg10Max = new(*m.MemoryPressureSomeAvg10)
	}
	return s, true
}

// ResourceSamples answers a machine's resource ring, oldest first, at a step of 1 minute (StepMinute) or 5 minutes
// (Step5Min), from memory: no query. A revoked machine and one that sent no report since the console started have
// none.
func (q *Queries) ResourceSamples(machineID string, stepMs int64) []ResourceSample {
	return q.stats.ring.samples(machineID, q.nowMs(), stepMs)
}

// SeedResourceSample puts a sample into a machine's ring at a time, as a heartbeat's report would. Only the demo calls
// it, to give its invented machines a day of history (demo.md, "History"); the console itself feeds the ring from the
// heartbeat alone.
func (q *Queries) SeedResourceSample(machineID string, at int64, s ResourceSample) {
	q.stats.ring.add(machineID, at, s)
}
