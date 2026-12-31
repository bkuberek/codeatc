package coordinators

import (
	"cmp"
	"context"
	"encoding/json"
	"slices"

	"github.com/bkuberek/codeatc/internal/console/terminal"
	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/store"
)

// chooseRoleMachine checks the actual launch path before ranking eligible machines.
// preferred keeps a standing role on its last machine while it remains eligible.
func (m *Module) chooseRoleMachine(ctx context.Context, p store.Project, r store.Role, in roleStart, provider, preferred string) (store.Machine, error) {
	machines, err := m.st.ListMachines(ctx, false)
	if err != nil {
		return store.Machine{}, err
	}
	settings, err := m.st.GetSettings(ctx)
	if err != nil {
		return store.Machine{}, err
	}
	windows, err := m.st.CurrentProviderWindows(ctx)
	if err != nil {
		return store.Machine{}, err
	}
	type candidate struct {
		machine store.Machine
		free    int
		used    float64
	}
	var candidates []candidate
	var refusal error
	slices.SortFunc(machines, func(a, b store.Machine) int { return cmp.Or(cmp.Compare(a.Name, b.Name), cmp.Compare(a.ID, b.ID)) })
	for _, machine := range machines {
		if !slices.Contains(p.AllowedMachineIDs, machine.ID) {
			continue
		}
		attempt := in
		attempt.Machine, attempt.Provider, attempt.resolvedProvider = machine.ID, provider, true
		attempt.safety = terminal.SafetyChecked
		empty := ""
		attempt.Prompt, attempt.Task = &empty, ""
		req, _, err := m.roleRequest(ctx, p, r, attempt)
		if err == nil {
			providers := manifestProviders(machine.Manifest)
			if report := report(machine); report != nil && len(report.Providers) > 0 {
				providers = report.Providers
			}
			for _, cli := range providers {
				if cli.Provider == provider && (!cli.Present || cli.SignIn == protocol.SignedOut) {
					err = protocol.Invalid("%s is missing or not signed in on %s", provider, machine.Name)
					break
				}
			}
		}
		if err == nil {
			_, err = m.term.Prepare(ctx, req, store.SystemActor)
		}
		if err == nil {
			err = m.checkCeiling(ctx, m.st.Queries, p, machine, provider)
		}
		if err == nil && in.coordinatorLane != "" {
			err = m.checkLimitsOf(ctx, p, &r, machine, provider)
		}
		if err != nil {
			if refusal == nil {
				refusal = err
			}
			continue
		}
		if machine.ID == preferred {
			return machine, nil
		}
		count, err := m.st.CountSessions(ctx, store.SessionFilter{MachineID: machine.ID, CapCounted: true, Kind: store.KindManaged, Live: true})
		if err != nil {
			return store.Machine{}, err
		}
		used := -1.0
		for _, w := range windows {
			if w.MachineID == machine.ID && w.Provider == provider && w.Freshness(m.nowMs()) != store.WindowExpired {
				used = max(used, w.UsedPct)
			}
		}
		if used < 0 {
			used = 101
		}
		candidates = append(candidates, candidate{machine, store.EffectiveWorkerCap(machine, settings) - count, used})
	}
	if len(candidates) == 0 {
		if refusal != nil {
			return store.Machine{}, refusal
		}
		return store.Machine{}, protocol.NewError(protocol.CodeLimitReached, "%s has no eligible allowed machine for role %s", p.Slug, r.Slug)
	}
	slices.SortStableFunc(candidates, func(a, b candidate) int { return cmp.Or(cmp.Compare(b.free, a.free), cmp.Compare(a.used, b.used)) })
	return candidates[0].machine, nil
}

// restartChosenRole preserves the last generation's choices across a machine failover.
func (m *Module) restartChosenRole(ctx context.Context, p store.Project, r store.Role, current store.Session, in roleStart, by store.Actor) (store.Session, error) {
	last := lastOptionsItem(current)
	r.Model, r.Effort = last.Model, last.Effort
	in.Provider, in.Model = current.Provider, last.Model
	in.AddDirs, in.CodexConfig = last.AddDirs, last.CodexConfig
	if in.Effort == "" {
		in.Effort = last.Effort
	}
	in.resolvedProvider = true
	machine, err := m.chooseRoleMachine(ctx, p, r, in, current.Provider, current.MachineID)
	if err != nil {
		return store.Session{}, err
	}
	if machine.ID == current.MachineID {
		in.safety = terminal.SafetyChecked
		return m.relaunchRole(ctx, p, r, current, in, by)
	}
	var spec struct {
		OpeningPrompt string `json:"opening_prompt"`
	}
	if err := json.Unmarshal(current.LaunchSpec, &spec); err != nil {
		return store.Session{}, err
	}
	if in.Prompt == nil {
		prompt := cmp.Or(spec.OpeningPrompt, last.Prompt)
		in.Prompt = &prompt
	}
	in.Machine, in.Name, in.AddDirs, in.CodexConfig = machine.ID, cmp.Or(in.Name, last.Name), last.AddDirs, last.CodexConfig
	in.safety = terminal.SafetyChecked
	req, _, err := m.roleRequest(ctx, p, r, in)
	if err != nil {
		return store.Session{}, err
	}
	prepared, err := m.term.Prepare(ctx, req, by)
	if err != nil {
		return store.Session{}, err
	}
	prepared.StartReason = store.StartRelaunch
	var session store.Session
	err = m.st.InTx(ctx, func(ctx context.Context, tx *store.Tx) error {
		if in.still != nil {
			if err := in.still(ctx, tx.Queries); err != nil {
				return err
			}
		}
		var err error
		session, _, err = tx.CreateLaunch(ctx, prepared)
		if err != nil {
			return err
		}
		return tx.SetRoleLane(ctx, r.ID, session.LaneID, false, by)
	})
	if err == nil {
		m.hub.Poke()
	}
	return session, err
}
