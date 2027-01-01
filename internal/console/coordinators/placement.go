package coordinators

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/bkuberek/codeatc/internal/console/terminal"
	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/store"
)

// placementListed is how many runners-up and how many skipped machines a placement's answer names.
const placementListed = 3

// placed is one machine that could take an automatically placed worker, with what ranks it.
type placed struct {
	machine store.Machine
	workers int
	cap     int
	free    int64
	console bool
}

// placeWorker chooses the machine of a worker launch that names no machine, or auto (coordinators.md, "Automatic
// placement"): among the project's allowed machines that would take it now, the fewest workers against the cap,
// then the most free memory, then away from the console's own machine, then by name and ID. lane is the launching
// coordinator's lane, empty for the owner; a coordinator's launch also keeps to the subscription ceiling. The
// machines in exclude are left out. It returns the machine and the line that says why.
func (m *Module) placeWorker(ctx context.Context, p store.Project, in protocol.LabLaunch, lane string, exclude ...string) (store.Machine, string, error) {
	settings, err := m.st.GetSettings(ctx)
	if err != nil {
		return store.Machine{}, "", err
	}
	if !settings.AutoPlacement {
		return store.Machine{}, "", protocol.Invalid("name the machine to launch on (atc_hosts lists them): automatic placement is off")
	}
	machines, err := m.st.ListMachines(ctx, false)
	if err != nil {
		return store.Machine{}, "", err
	}
	consoleMachine := ""
	if machine, err := m.st.DefaultCoordinatorMachine(ctx); err == nil {
		consoleMachine = machine.ID
	} else if !errors.Is(err, store.ErrNotFound) {
		return store.Machine{}, "", err
	}
	slices.SortFunc(machines, func(a, b store.Machine) int { return cmp.Or(cmp.Compare(a.Name, b.Name), cmp.Compare(a.ID, b.ID)) })
	var candidates []placed
	var skipped []string
	var refusal *protocol.Error
	limited := false
	for _, machine := range machines {
		if !slices.Contains(p.AllowedMachineIDs, machine.ID) || slices.Contains(exclude, machine.ID) {
			continue
		}
		reason, err := m.placementBlock(ctx, p, machine, in, lane)
		if err != nil {
			return store.Machine{}, "", err
		}
		if reason != nil {
			skipped = append(skipped, machine.Name+": "+reason.Detail.Message)
			if refusal == nil {
				refusal = reason
			}
			limited = limited || reason.Code() == protocol.CodeLimitReached
			continue
		}
		workers, err := m.st.CountSessions(ctx, store.SessionFilter{MachineID: machine.ID, CapCounted: true, Kind: store.KindManaged, Live: true})
		if err != nil {
			return store.Machine{}, "", err
		}
		c := placed{machine: machine, workers: workers, cap: store.EffectiveWorkerCap(machine, settings), console: machine.ID == consoleMachine}
		if r := report(machine); r != nil {
			c.free = r.Machine.MemoryAvailableBytes
		}
		candidates = append(candidates, c)
	}
	if len(candidates) == 0 {
		if len(skipped) == 0 {
			return store.Machine{}, "", protocol.NewError(protocol.CodeLimitReached, "%s may use no machine: the owner allows it none", p.Slug)
		}
		if !limited {
			// No machine was skipped for a limit: the launch itself is refused (a mode, a folder, an option), and waiting
			// would not help, so say that as it is, as a launch on a named machine would.
			return store.Machine{}, "", refusal
		}
		return store.Machine{}, "", protocol.NewError(protocol.CodeLimitReached, "no machine can take the worker now: %s", strings.Join(skipped, "; "))
	}
	slices.SortStableFunc(candidates, comparePlaced)
	if m.placed != nil {
		m.placed(candidates[0].machine)
	}
	return candidates[0].machine, placementLine(candidates, skipped), nil
}

// comparePlaced ranks machines for a placement: the fewest workers against the cap (compared exactly, as
// a.workers × b.cap against b.workers × a.cap), then the most free memory, then away from the console's own machine.
// Machines come sorted by name and ID, and the sort is stable.
func comparePlaced(a, b placed) int {
	load := cmp.Compare(a.workers*b.cap, b.workers*a.cap)
	console := 0
	switch {
	case a.console && !b.console:
		console = 1
	case b.console && !a.console:
		console = -1
	}
	return cmp.Or(load, cmp.Compare(b.free, a.free), console)
}

// placementLine is the answer's placement: the machine and why, then the runners-up and the skipped machines.
func placementLine(candidates []placed, skipped []string) string {
	describe := func(c placed) string {
		return fmt.Sprintf("%s: %d of %d workers, %s free", c.machine.Name, c.workers, c.cap, formatGiB(c.free))
	}
	line := "placed on " + describe(candidates[0])
	var then []string
	for _, c := range candidates[1:min(len(candidates), placementListed+1)] {
		then = append(then, describe(c))
	}
	if len(then) > 0 {
		line += "; then " + strings.Join(then, ", ")
	}
	if len(skipped) > 0 {
		line += "; skipped " + strings.Join(skipped[:min(len(skipped), placementListed)], ", ")
	}
	return line
}

// placementBlock is why a machine cannot take the placed worker now, nil when it can: the machine's blocks
// (atc_hosts), the provider missing or signed out there, the launch invalid there, and for a coordinator the
// subscription ceiling. An error of its own is the second value.
func (m *Module) placementBlock(ctx context.Context, p store.Project, machine store.Machine, in protocol.LabLaunch, lane string) (*protocol.Error, error) {
	blocks, err := m.machineBlocks(ctx, machine)
	if err != nil {
		return nil, err
	}
	if len(blocks) > 0 {
		return protocol.NewError(protocol.CodeLimitReached, "%s", blocks[0]), nil
	}
	providers := manifestProviders(machine.Manifest)
	if r := report(machine); r != nil && len(r.Providers) > 0 {
		providers = r.Providers
	}
	for _, cli := range providers {
		if cli.Provider != in.Provider {
			continue
		}
		if !cli.Present {
			return protocol.NewError(protocol.CodeLimitReached, "%s is missing", in.Provider), nil
		}
		if cli.SignIn == protocol.SignedOut {
			return protocol.NewError(protocol.CodeLimitReached, "%s is not signed in", in.Provider), nil
		}
	}
	attempt := in
	attempt.LaunchID = protocol.NewULID()
	req := workerRequest(p, machine, lane, attempt)
	req.CoordinatorScope = lane != ""
	req.Safety = terminal.SafetyChecked
	_, err = m.term.Prepare(ctx, req, store.SystemActor)
	if err == nil && lane != "" {
		err = m.checkCeiling(ctx, m.st.Queries, p, machine, in.Provider, guardLaunch{IssueRef: in.IssueRef})
	}
	var refused *protocol.Error
	if err != nil && !errors.As(err, &refused) {
		return nil, err
	}
	return refused, nil
}

// placeAndLaunch places a worker and launches it with start on the machine placed. Placement counts outside the
// launch's transaction, so two launches at once can choose the same machine and the second be refused its last
// place: a start refused limit_reached is placed once more without that machine (coordinators.md, "Automatic
// placement"), and when no other machine can take it the first refusal stands. It returns the placement's line.
func (m *Module) placeAndLaunch(ctx context.Context, p store.Project, in protocol.LabLaunch, lane string, start func(store.Machine) error) (string, error) {
	target, line, err := m.placeWorker(ctx, p, in, lane)
	if err != nil {
		return "", err
	}
	err = start(target)
	var refused *protocol.Error
	if !errors.As(err, &refused) || refused.Code() != protocol.CodeLimitReached {
		return line, err
	}
	again, againLine, placeErr := m.placeWorker(ctx, p, in, lane, target.ID)
	if placeErr != nil {
		return "", err
	}
	return againLine, start(again)
}
