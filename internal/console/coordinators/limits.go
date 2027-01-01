package coordinators

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/store"
)

// The limits of coordinators.md, "Limits", that are not columns of a project.
const (
	// DefaultLaunchesPerHour is how many workers a project's coordinators may launch in an hour unless the project
	// sets its own launches_per_hour (0 is no limit).
	DefaultLaunchesPerHour = store.DefaultLaunchesPerHour
	// DefaultWorkerCap is how many workers of all projects a machine takes when neither its worker_cap nor the
	// default_worker_cap setting says: the default of a missing row (data-model.md, "Settings").
	DefaultWorkerCap = store.DefaultWorkerCap
)

// settings are the runtime settings, from the store's memory: no read of the database.
func (m *Module) consoleSettings(ctx context.Context) (store.Settings, error) {
	return m.st.GetSettings(ctx)
}

// formatGiB writes a number of bytes as GiB, with one decimal when it is not whole: "4 GiB", "3.5 GiB".
func formatGiB(n int64) string {
	if n%(1<<30) == 0 {
		return fmt.Sprintf("%d GiB", n>>30)
	}
	return fmt.Sprintf("%.1f GiB", float64(n)/(1<<30))
}

// report is the machine's last resource report, or nil when it has none that reads.
func report(machine store.Machine) *protocol.ResourceReport {
	var r protocol.ResourceReport
	if len(machine.LastReport) == 0 || json.Unmarshal(machine.LastReport, &r) != nil {
		return nil
	}
	return &r
}

// liveWorkers counts the live managed workers of a filter: a project's, or a machine's across every project.
func (m *Module) liveWorkers(ctx context.Context, f store.SessionFilter) (int, error) {
	f.Role, f.Kind, f.Live = store.RoleWorker, store.KindManaged, true
	return m.st.CountSessions(ctx, f)
}

// machineBlocks lists why the machine takes no coordinator's worker now, whatever the project: the owner's mark,
// reachability, capacity, memory and its cap of workers. It is empty when the machine would take one.
func (m *Module) machineBlocks(ctx context.Context, machine store.Machine) ([]string, error) {
	return m.machineBlocksWith(ctx, m.st.Queries, machine)
}

func (m *Module) machineBlocksWith(ctx context.Context, q *store.Queries, machine store.Machine) ([]string, error) {
	settings, err := q.GetSettings(ctx)
	if err != nil {
		return nil, err
	}
	var blocks []string
	if !machine.AllowWorkers {
		blocks = append(blocks, "the owner has not marked it available for workers")
	}
	if !machine.Reachable {
		blocks = append(blocks, "it is unreachable")
	}
	if r := report(machine); r == nil {
		blocks = append(blocks, "it has not reported its resources")
	} else {
		if !machine.CapacityAvailable {
			reasons := strings.Join(r.Capacity.Reasons, ", ")
			if reasons == "" {
				reasons = "no reason given"
			}
			blocks = append(blocks, "it reports no capacity ("+reasons+")")
		}
		if r.Machine.MemoryPressure == protocol.PressureWarn || r.Machine.MemoryPressure == protocol.PressureCritical {
			blocks = append(blocks, "its memory pressure is "+r.Machine.MemoryPressure)
		}
		if r.Machine.MemoryAvailableBytes < settings.MemoryFloorBytes {
			blocks = append(blocks, fmt.Sprintf("it has %.1f GiB of memory free, below the floor of %s",
				float64(r.Machine.MemoryAvailableBytes)/(1<<30), formatGiB(settings.MemoryFloorBytes)))
		}
	}
	// The cap counts workers and role sessions alike (roles.md, "Limits").
	workers, err := q.CountSessions(ctx, store.SessionFilter{MachineID: machine.ID, CapCounted: true, Kind: store.KindManaged, Live: true})
	if err != nil {
		return nil, err
	}
	if limit := store.EffectiveWorkerCap(machine, settings); workers >= limit {
		blocks = append(blocks, fmt.Sprintf("it runs %d workers, its cap", workers))
	}
	return blocks, nil
}

// checkLimits refuses a coordinator's launch of a worker of a provider on a machine, into a stream (its ID or slug, ""
// for none), that one of the project's limits or the stream's cap forbids, with limit_reached and a reason the
// coordinator can act on (coordinators.md, "Limits").
func (m *Module) checkLimits(ctx context.Context, p store.Project, machine store.Machine, provider, stream string, launch guardLaunch) error {
	return m.checkLimitsWith(ctx, m.st.Queries, p, nil, notLead, machine, provider, stream, launch)
}

// checkLimitsOf is checkLimits for a worker (role nil) or a session of an on-demand role, which max_sessions bounds in
// place of max_workers (roles.md, "Limits").
func (m *Module) checkLimitsOf(ctx context.Context, p store.Project, role *store.Role, machine store.Machine, provider string, launch guardLaunch) error {
	return m.checkLimitsWith(ctx, m.st.Queries, p, role, notLead, machine, provider, "", launch)
}

func (m *Module) checkLimitsWith(ctx context.Context, q *store.Queries, p store.Project, role *store.Role, lead int, machine store.Machine, provider, stream string, launch guardLaunch) error {
	refuse := func(format string, args ...any) error {
		return protocol.NewError(protocol.CodeLimitReached, "%s: "+format, append([]any{p.Slug}, args...)...)
	}
	if !slices.Contains(p.AllowedMachineIDs, machine.ID) {
		machines, err := q.ListMachines(ctx, true)
		names := map[string]string{}
		for _, host := range machines {
			names[host.ID] = host.Name
		}
		if err != nil {
			return err
		}
		var allowed []string
		for _, id := range p.AllowedMachineIDs {
			allowed = append(allowed, names[id])
		}
		return refuse("the project may use %s, not %s", orNone(allowed), machine.Name)
	}
	blocks, err := m.machineBlocksWith(ctx, q, machine)
	if err != nil {
		return err
	}
	if len(blocks) > 0 {
		return refuse("%s takes no worker now: %s", machine.Name, strings.Join(blocks, "; "))
	}
	return m.projectLimitsOf(ctx, q, p, role, lead, machine, provider, stream, launch)
}

// ProjectLimits is the part of the limits a schedule's launch and its resume of a worker are bound by (schedules.md,
// "Gates", step 4), read on the firing's transaction: the project's live managed workers against max_workers, its
// worker launches of the last hour against launches_per_hour, and the subscription ceiling of the provider on the
// machine, and the cap of the worker's stream (its ID, "" for none). A failure is limit_reached; the machine policy
// is not checked, since the owner named the machine.
func (m *Module) ProjectLimits(ctx context.Context, tx *store.Tx, p store.Project, machine store.Machine, provider, stream string) error {
	return m.projectLimitsOf(ctx, tx.Queries, p, nil, notLead, machine, provider, stream, guardLaunch{})
}

// projectLimitsOf is the project's policy for a worker (role nil) into a stream (its ID or slug, "" for none), for a
// session of an on-demand role, which max_sessions bounds in place of max_workers and the stream's cap, or for a lead
// (lead above 0), which the lead settings bound in their place.
func (m *Module) projectLimitsOf(ctx context.Context, q *store.Queries, p store.Project, role *store.Role, lead int, machine store.Machine, provider, stream string, launch guardLaunch) error {
	refuse := func(format string, args ...any) error {
		return protocol.NewError(protocol.CodeLimitReached, "%s: "+format, append([]any{p.Slug}, args...)...)
	}
	if role != nil {
		live, err := m.liveRoleSessions(ctx, q, p, *role)
		if err != nil {
			return err
		}
		if live >= role.MaxSessions {
			return refuse("the role %s has %d live sessions, its max_sessions; stop a finished one or wait", role.Slug, live)
		}
	} else if lead > notLead {
		// A lead is bound by the lead settings, not by max_workers or its stream's cap (coordinators.md, "Leads").
		if err := leadLimits(ctx, q, p, stream); err != nil {
			return err
		}
	} else {
		workers, err := q.CountSessions(ctx, store.SessionFilter{ProjectID: p.ID, Role: store.RoleWorker, Kind: store.KindManaged, Live: true})
		if err != nil {
			return err
		}
		if workers >= p.MaxWorkers {
			return refuse("%d workers of the project are live, its limit is %d; stop a finished one or wait", workers, p.MaxWorkers)
		}
		if err := streamCap(ctx, q, p, stream); err != nil {
			return err
		}
	}
	launched, err := q.CountWorkerLaunchesSince(ctx, p.ID, m.nowMs()-time.Hour.Milliseconds())
	if err != nil {
		return err
	}
	if p.LaunchesPerHour > 0 && launched >= p.LaunchesPerHour {
		return refuse("the project launched %d workers in the last hour, its limit is %d (the owner sets launches_per_hour)", launched, p.LaunchesPerHour)
	}
	return m.checkCeiling(ctx, q, p, machine, provider, launch)
}

// launchesLastHour counts the generations of the project's managed workers that a launch or a relaunch started in
// the last hour, so a relaunch counts as a launch and a /clear does not (coordinators.md, "Limits", step 4).
func (m *Module) launchesLastHour(ctx context.Context, projectID string) (int, error) {
	return m.st.CountWorkerLaunchesSince(ctx, projectID, m.nowMs()-time.Hour.Milliseconds())
}

// checkCeiling refuses a launch when the project's budget guard is off, and the guard decides when it is on
// (guard.go). Off, it refuses one when a subscription window of the provider on the machine's login is above the
// project's ceiling, whichever machine of that login reported it (CurrentProviderWindows). A reading past its reset
// is unknown, and does not refuse; no reading does not either.
func (m *Module) checkCeiling(ctx context.Context, q *store.Queries, p store.Project, machine store.Machine, provider string, launch guardLaunch) error {
	if g := p.EconomySettings().BudgetGuard; g.Enabled {
		return m.checkGuard(ctx, q, p, g, machine, provider, launch)
	}
	return m.subscriptionCeiling(ctx, q, p, machine, provider)
}

// subscriptionCeiling is the ceiling alone, whether or not the budget guard is on: what a role start that is not a
// coordinator's (the owner's or the console's own) checks when it chooses a machine (roles.md, "Machine choice").
func (m *Module) subscriptionCeiling(ctx context.Context, q *store.Queries, p store.Project, machine store.Machine, provider string) error {
	windows, err := q.CurrentProviderWindows(ctx)
	if err != nil {
		return err
	}
	now := m.nowMs()
	for _, w := range windows {
		if w.MachineID != machine.ID || w.Provider != provider || w.Freshness(now) == store.WindowExpired {
			continue
		}
		if w.UsedPct > float64(p.SubscriptionCeilingPct) {
			resets := ""
			if w.ResetsAt != nil {
				resets = fmt.Sprintf("; it resets in %s", (time.Duration(*w.ResetsAt-now) * time.Millisecond).Round(time.Minute))
			}
			return protocol.NewError(protocol.CodeLimitReached, "%s: the %s %s window on %s is at %.0f%%, above the ceiling of %d%%%s",
				p.Slug, provider, w.WindowName, machine.Name, w.UsedPct, p.SubscriptionCeilingPct, resets)
		}
	}
	return nil
}

func orNone(names []string) string {
	if len(names) == 0 {
		return "no machine"
	}
	return strings.Join(names, ", ")
}

// launchLimits is the final check under the launch transaction's write lock; stream is the ID of the launch's stream,
// "" for none. A coordinator's launch first checks the project's autonomy level and the kill switches as the transaction
// reads them, then the limits.
func (m *Module) launchLimits(ctx context.Context, q *store.Queries, p store.Project, machine store.Machine, slug, provider, issueRef, stream string, lead int, coordinator bool) error {
	if coordinator {
		if err := gateWith(ctx, q, p); err != nil {
			return err
		}
	}
	var role *store.Role
	if slug != "" && slug != store.RoleWorker && slug != store.RoleCoordinator && slug != store.RoleDriven {
		r, err := q.FindRole(ctx, p.ID, slug)
		if err != nil {
			return err
		}
		role = &r
		live, err := m.liveRoleSessions(ctx, q, p, r)
		if err != nil {
			return err
		}
		if live >= r.MaxSessions {
			return protocol.NewError(protocol.CodeLimitReached, "%s: the role %s has %d live sessions, its max_sessions; stop one first", p.Slug, r.Slug, live)
		}
	}
	if coordinator {
		return m.checkLimitsWith(ctx, q, p, role, lead, machine, provider, stream, guardLaunch{IssueRef: issueRef})
	}
	return nil
}
