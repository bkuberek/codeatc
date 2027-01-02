package logins

import (
	"net/http"
	"slices"
	"sort"

	"github.com/bkuberek/codeatc/internal/console"
	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/store"
)

// Account is one provider of a machine as the Subscriptions panel shows it.
type Account struct {
	Provider     string            `json:"provider"`
	Present      bool              `json:"present"`
	Version      string            `json:"version"`
	SignIn       string            `json:"sign_in"`
	CheckedAt    *int64            `json:"checked_at"`
	Subscription *SubscriptionView `json:"subscription"`
	Windows      []WindowView      `json:"windows"`
	Sessions     []SessionView     `json:"sessions"`
	Login        *View             `json:"login"`
}

// SubscriptionView is the effective subscription of a machine and provider.
type SubscriptionView struct {
	ID       string  `json:"id"`
	Name     string  `json:"name"`
	PlanType *string `json:"plan_type"`
	Manual   bool    `json:"manual"`
}

// WindowView is the newest reading of one window of the subscription.
type WindowView struct {
	WindowName string   `json:"window_name"`
	UsedPct    *float64 `json:"used_pct"`
	Freshness  string   `json:"freshness"`
	AtLeast    bool     `json:"at_least"`
	ObservedAt int64    `json:"observed_at"`
	ResetsAt   *int64   `json:"resets_at"`
	Machine    string   `json:"machine"`
	// EvenPct is the window's pace (coordinators.md, "Budget guard"); null without one.
	EvenPct *float64 `json:"even_pct"`
}

// SessionView is a live session of the provider on the machine.
type SessionView struct {
	LaneID    string  `json:"lane_id"`
	Handle    string  `json:"handle"`
	Title     *string `json:"title"`
	State     string  `json:"state"`
	Role      string  `json:"role"`
	ProjectID *string `json:"project_id"`
}

// MachineRef is the machine of the view.
type MachineRef struct {
	ID             string `json:"id"`
	Name           string `json:"name"`
	Status         string `json:"status"`
	Reachable      bool   `json:"reachable"`
	LoginSupported bool   `json:"login_supported"`
	// EnvRefused is the machine's env_refused warning: atcd refuses its env file, so the sign-in checks are unknown
	// and subscription detection waits. It never carries the file's contents.
	EnvRefused bool `json:"env_refused"`
}

// subscriptions is GET /v1/machines/{id}/subscriptions.
func (m *Module) subscriptions(w http.ResponseWriter, r *http.Request, _ console.Owner) error {
	ctx := r.Context()
	machine, err := m.machine(ctx, r.PathValue("id"))
	if err != nil {
		return err
	}
	assigned, err := m.st.MachineSubscriptions(ctx)
	if err != nil {
		return err
	}
	subs, err := m.st.ListSubscriptions(ctx)
	if err != nil {
		return err
	}
	byID := map[string]store.Subscription{}
	for _, s := range subs {
		byID[s.ID] = s
	}
	readings, err := m.st.LatestProviderWindows(ctx)
	if err != nil {
		return err
	}
	guard, err := m.st.BudgetGuardOn(ctx)
	if err != nil {
		return err
	}
	machines, err := m.st.ListMachines(ctx, true)
	if err != nil {
		return err
	}
	names := map[string]string{}
	for _, mm := range machines {
		names[mm.ID] = mm.Name
	}
	sessions, err := m.st.ListSessions(ctx, store.SessionFilter{MachineID: machine.ID, Live: true, Limit: 1000})
	if err != nil {
		return err
	}
	now := m.st.Now().UnixMilli()
	reported := report(machine)
	m.mu.Lock()
	m.prune()
	current := map[string]*login{}
	for _, p := range []string{protocol.ProviderClaude, protocol.ProviderCodex} {
		if l, ok := m.byKey[machine.ID+"/"+p]; ok {
			current[p] = l
		}
	}
	m.mu.Unlock()

	accounts := make([]Account, 0, 2)
	for _, provider := range []string{protocol.ProviderClaude, protocol.ProviderCodex} {
		a := Account{Provider: provider, SignIn: protocol.SignedUnknown, Windows: []WindowView{}, Sessions: []SessionView{}}
		for _, p := range reported {
			if p.Provider != provider {
				continue
			}
			a.Present, a.Version, a.SignIn = p.Present, protocol.CLIVersion(p.Version), p.SignIn
			if p.CheckedAgeMs != nil && machine.ReportedAt != nil {
				at := *machine.ReportedAt - *p.CheckedAgeMs
				a.CheckedAt = &at
			}
		}
		subID := ""
		for _, s := range assigned {
			if s.MachineID == machine.ID && s.Provider == provider && s.SubscriptionID != nil {
				subID = *s.SubscriptionID
				sub := byID[subID]
				a.Subscription = &SubscriptionView{ID: subID, Name: sub.Name, PlanType: sub.PlanType, Manual: s.Manual}
			}
		}
		a.Windows = windows(readings, provider, subID, machine.ID, names, now)
		for _, s := range sessions {
			if s.Provider == provider {
				a.Sessions = append(a.Sessions, SessionView{LaneID: s.LaneID, Handle: s.Handle, Title: s.Title, State: s.State, Role: s.Role, ProjectID: s.ProjectID})
			}
		}
		if l := current[provider]; l != nil {
			v := l.view()
			a.Login = &v
		}
		accounts = append(accounts, a)
	}
	status := "unreachable"
	if machine.Reachable {
		status = "reachable"
	}
	protocol.WriteJSON(w, http.StatusOK, map[string]any{
		"machine": MachineRef{ID: machine.ID, Name: machine.Name, Status: status, Reachable: machine.Reachable, LoginSupported: supported(machine),
			EnvRefused: slices.Contains(reportWarnings(machine), protocol.WarnEnvRefused)},
		"as_of":     now,
		"providers": accounts,
		// pace_guard: a project's budget guard is on, so the panel draws each window's pace mark.
		"pace_guard": guard,
	})
	return nil
}

// windows are the subscription's current windows: the newest reading of each window from any machine, or only this
// machine's unattributed readings when there is no subscription. Five-hour first, then weekly, then by name.
func windows(readings []store.ProviderWindow, provider, subID, machineID string, names map[string]string, now int64) []WindowView {
	best := map[string]store.ProviderWindow{}
	for _, w := range readings {
		if w.Provider != provider {
			continue
		}
		if subID != "" && (w.SubscriptionID == nil || *w.SubscriptionID != subID) {
			continue
		}
		if subID == "" && (w.SubscriptionID != nil || w.MachineID != machineID) {
			continue
		}
		if prev, ok := best[w.WindowName]; !ok || w.ObservedAt > prev.ObservedAt {
			best[w.WindowName] = w
		}
	}
	out := make([]WindowView, 0, len(best))
	for _, w := range best {
		v := WindowView{WindowName: w.WindowName, Freshness: w.Freshness(now), ObservedAt: w.ObservedAt, ResetsAt: w.ResetsAt, Machine: names[w.MachineID]}
		if v.Freshness != store.WindowExpired {
			pct := w.UsedPct
			v.UsedPct = &pct
			v.EvenPct = w.EvenPctOf(now)
		}
		v.AtLeast = v.Freshness == store.WindowAged
		out = append(out, v)
	}
	sort.Slice(out, func(i, j int) bool { return windowOrder(out[i].WindowName) < windowOrder(out[j].WindowName) })
	return out
}

func windowOrder(name string) string {
	switch name {
	case "five_hour":
		return "0"
	case "weekly":
		return "1"
	}
	return "2" + name
}
