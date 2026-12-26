package console

import (
	"encoding/json"

	"github.com/bkuberek/codeatc/internal/health"
	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/store"
)

// cpuWindowMinutes is how many minutes of the ring the CPU rule is given. The rule needs the CPUBusyMinutes minutes
// that end with the newest sample's, and the newest sample is the previous minute's until the first heartbeat of the
// current one, so the window is a minute longer than the rule to keep the rule's answer steady across a minute's turn.
const cpuWindowMinutes = health.CPUBusyMinutes + 1

// machineHealth evaluates a machine's health (metrics.md, "Machine health") from the view's status and os, the
// machine's newest report (the heartbeat memory, already applied to m) and the ring's last minutes. It runs no query.
func (c *Console) machineHealth(m store.Machine, v MachineView) health.Health {
	in := health.Input{Status: v.Status, OS: v.OS, ReportedAt: m.ReportedAt, Now: c.nowMs()}
	if len(m.LastReport) > 0 {
		var report protocol.ResourceReport
		if json.Unmarshal(m.LastReport, &report) == nil {
			in.Report = &report
		}
	}
	for _, s := range c.st.LatestResourceSamples(m.ID, cpuWindowMinutes) {
		in.CPU = append(in.CPU, health.CPUMinute{T: s.T, Pct: s.CPUUsedPct})
	}
	return health.Evaluate(in)
}
