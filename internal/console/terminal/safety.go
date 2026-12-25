package terminal

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/store"
)

// labdMemoryFloorBytes is atcd's own capacity rule, a constant of atcd (worker-protocol.md, "Heartbeat"): it reports
// memory_low below it, whatever the console's memory_floor_bytes setting.
const labdMemoryFloorBytes int64 = 4 << 30

// Safety says whether a launch checks the machine's safeties before it is stored (terminal.md, "Owner override").
// The zero value checks nothing: a coordinator's launch is checked by the coordinators feature's limits, an approval
// by the same limits when it is decided, the owner's launch through atc is left pending as before, and none of them
// can launch over a safety.
type Safety int

const (
	// SafetyUnchecked stores the launch as it is: every caller but the owner's browser.
	SafetyUnchecked Safety = iota
	// SafetyChecked refuses with 409 launch_blocked, naming each safety, when one blocks the launch.
	SafetyChecked
	// SafetyOverride launches over the safeties that block it, as the owner asked after the refusal said which.
	SafetyOverride
)

// OwnerSafety is the safety of a launch the owner's browser asks for: checked, or over the safeties when the
// request says override.
func OwnerSafety(override bool) Safety {
	if override {
		return SafetyOverride
	}
	return SafetyChecked
}

// MachineSafeties lists what blocks a launch of the project on the machine now: the machine is not one the project
// may use, it has not reported, it reports no capacity (with atcd's reasons), its memory is below the
// memory_floor_bytes setting or under pressure, or, for a worker, it runs its cap of workers (its worker_cap, else the
// default_worker_cap setting). The cap counts workers and role sessions, and a coordinator or a driven lane of Resume
// here adds none, so the cap does not block one of them; every other safety does. Reachability is not among them:
// it is checked first, and no override passes it. allow_workers is the owner's policy for coordinators, not a
// safety: the owner may launch on a machine they have not marked. The project's own limits (max_workers,
// launches_per_hour, the subscription ceiling) are its policy for coordinators, not a safety of the machine, and are
// not here either. The settings come from the store's memory.
func (m *Module) MachineSafeties(ctx context.Context, machine store.Machine, project store.Project, role string) ([]protocol.LaunchBlock, error) {
	return m.MachineSafetiesWith(ctx, m.routes.Store().Queries, machine, project, role)
}

// MachineSafetiesWith reads counts using the caller's transaction.
func (m *Module) MachineSafetiesWith(ctx context.Context, st *store.Queries, machine store.Machine, project store.Project, role string) ([]protocol.LaunchBlock, error) {
	settings, err := st.GetSettings(ctx)
	if err != nil {
		return nil, err
	}
	floor := settings.MemoryFloorBytes
	var blocks []protocol.LaunchBlock
	add := func(code, format string, args ...any) {
		if !slices.ContainsFunc(blocks, func(b protocol.LaunchBlock) bool { return b.Code == code }) {
			blocks = append(blocks, protocol.LaunchBlock{Code: code, Message: fmt.Sprintf(format, args...)})
		}
	}
	if !slices.Contains(project.AllowedMachineIDs, machine.ID) {
		allowed, err := machineNames(ctx, st, project.AllowedMachineIDs)
		if err != nil {
			return nil, err
		}
		add(protocol.BlockNotAllowed, "the project %s may use %s, not %s", project.Slug, allowed, machine.Name)
	}
	var r protocol.ResourceReport
	if len(machine.LastReport) == 0 || json.Unmarshal(machine.LastReport, &r) != nil {
		add(protocol.BlockNoReport, "%s has not reported its resources yet", machine.Name)
	} else {
		if r.Machine.MemoryAvailableBytes < floor {
			add(protocol.BlockMemoryLow, "%s has %.1f GiB of memory free, below the floor of %s", machine.Name,
				float64(r.Machine.MemoryAvailableBytes)/(1<<30), formatGiB(floor))
		}
		if r.Machine.MemoryPressure == protocol.PressureWarn || r.Machine.MemoryPressure == protocol.PressureCritical {
			add(protocol.BlockMemoryPressure, "the memory pressure of %s is %s", machine.Name, r.Machine.MemoryPressure)
		}
		if !machine.CapacityAvailable {
			for _, reason := range r.Capacity.Reasons {
				switch reason {
				case protocol.ReasonMemoryLow:
					add(reason, "%s has less than %d GiB of memory free, atcd's own floor", machine.Name, labdMemoryFloorBytes>>30)
				case protocol.ReasonMemoryPressure:
					add(reason, "the memory pressure of %s is critical", machine.Name)
				case protocol.ReasonDiskLow:
					add(reason, "the home volume of %s has less than 10 GiB free", machine.Name)
				case protocol.ReasonTmuxMissing:
					add(reason, "tmux is not installed on %s", machine.Name)
				}
			}
		}
	}
	// A machine that reports no capacity blocks even when no cause above names why: its atcd takes no launch.
	if !machine.CapacityAvailable && onlyPolicy(blocks) {
		add(protocol.BlockNoCapacity, "%s reports no capacity", machine.Name)
	}
	if role == protocol.RoleCoordinator || role == protocol.RoleDriven {
		return blocks, nil
	}
	// The cap counts workers and role sessions alike (roles.md, "Limits"): a machine's capacity is physical.
	workers, err := st.CountSessions(ctx, store.SessionFilter{
		MachineID: machine.ID, CapCounted: true, Kind: store.KindManaged, Live: true,
	})
	if err != nil {
		return nil, err
	}
	if limit := store.EffectiveWorkerCap(machine, settings); workers >= limit {
		add(protocol.BlockWorkerCap, "%s runs %d workers, its cap is %d", machine.Name, workers, limit)
	}
	return blocks, nil
}

// onlyPolicy says the blocks name no cause of the machine's own, at most the project's choice of machines.
func onlyPolicy(blocks []protocol.LaunchBlock) bool {
	return !slices.ContainsFunc(blocks, func(b protocol.LaunchBlock) bool { return b.Code != protocol.BlockNotAllowed })
}

// guard checks the machine's safeties for a launch the owner's browser asks for, before anything is stored, and
// answers the safeties the launch goes over: none when nothing blocks it. An unreachable machine is a hard stop,
// 409 machine_unreachable, because nothing can launch there. Otherwise a safety that blocks refuses the launch with
// 409 launch_blocked naming each one, unless the request asked to launch over them, which a machine whose atcd does
// not name the owner_override feature cannot do: an older atcd would leave the launch pending until it expired.
func (m *Module) guard(ctx context.Context, safety Safety, machine store.Machine, project store.Project, role string) ([]protocol.LaunchBlock, error) {
	return m.guardWith(ctx, m.routes.Store().Queries, safety, machine, project, role)
}

func (m *Module) guardWith(ctx context.Context, q *store.Queries, safety Safety, machine store.Machine, project store.Project, role string) ([]protocol.LaunchBlock, error) {
	if safety == SafetyUnchecked {
		return nil, nil
	}
	if !machine.Reachable {
		err := protocol.NewError(protocol.CodeMachineUnreachable, "%s is unreachable, so nothing can launch there: wake it or launch elsewhere", machine.Name)
		err.Detail.Blocks = []protocol.LaunchBlock{{Code: protocol.BlockUnreachable, Message: machine.Name + " is unreachable"}}
		return nil, err
	}
	blocks, err := m.MachineSafetiesWith(ctx, q, machine, project, role)
	if err != nil || len(blocks) == 0 {
		return nil, err
	}
	why := make([]string, len(blocks))
	for i, b := range blocks {
		why[i] = b.Message
	}
	if !supportsOverride(machine) {
		outdated := protocol.LaunchBlock{Code: protocol.BlockLabdOutdated, Message: "upgrade atcd on " + machine.Name + ": its atcd cannot launch over these"}
		return nil, protocol.Blocked(append(blocks, outdated), false, "%s takes no launch now (%s), and its atcd cannot launch over that: upgrade atcd on %s",
			machine.Name, strings.Join(why, "; "), machine.Name)
	}
	if safety != SafetyOverride {
		return nil, protocol.Blocked(blocks, true, "%s takes no launch now: %s. Send the launch again with override to launch anyway",
			machine.Name, strings.Join(why, "; "))
	}
	return blocks, nil
}

// supportsOverride says the machine's atcd named the owner_override feature at its last session open.
func supportsOverride(machine store.Machine) bool {
	return protocol.HasFeature(protocol.ManifestFeatures(machine.Manifest), protocol.FeatureOwnerOverride)
}

// formatGiB writes a number of bytes as GiB, with one decimal when it is not whole: "4 GiB", "3.5 GiB".
func formatGiB(n int64) string {
	if n%(1<<30) == 0 {
		return fmt.Sprintf("%d GiB", n>>30)
	}
	return fmt.Sprintf("%.1f GiB", float64(n)/(1<<30))
}

// machineNames is the names of machines by ID, in order, for a message.
func machineNames(ctx context.Context, st *store.Queries, ids []string) (string, error) {
	if len(ids) == 0 {
		return "no machine", nil
	}
	machines, err := st.ListMachines(ctx, true)
	if err != nil {
		return "", err
	}
	names := make([]string, 0, len(ids))
	for _, id := range ids {
		i := slices.IndexFunc(machines, func(m store.Machine) bool { return m.ID == id })
		if i >= 0 {
			names = append(names, machines[i].Name)
		}
	}
	return strings.Join(names, ", "), nil
}
