package logins

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"

	"github.com/bkuberek/codeatc/internal/console"
	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/store"
)

// startBody is POST /v1/machines/{id}/logins.
type startBody struct {
	Provider string `json:"provider"`
	Method   string `json:"method"`
	Confirm  bool   `json:"confirm"`
}

// start begins a sign-in: it checks the machine, stores the login in memory, asks atcd for its relay, and answers
// at once in state starting.
func (m *Module) start(w http.ResponseWriter, r *http.Request, owner console.Owner) error {
	var body startBody
	if err := protocol.DecodeBody(w, r, &body); err != nil {
		return err
	}
	if !protocol.ValidProvider(body.Provider) {
		return protocol.Invalid("provider is claude or codex")
	}
	if body.Method == "" {
		body.Method = protocol.DefaultLoginMethod(body.Provider)
	}
	if !protocol.ValidLoginMethod(body.Provider, body.Method) {
		return protocol.Invalid("method is claudeai or console for claude, and device for codex")
	}
	if !body.Confirm {
		return protocol.Invalid("confirm that signing in replaces the machine's current %s account", body.Provider)
	}
	ctx := r.Context()
	machine, err := m.machine(ctx, r.PathValue("id"))
	if err != nil {
		return err
	}
	if err := usable(machine); err != nil {
		return err
	}
	if p, ok := reportedProvider(machine, body.Provider); ok && !p.Present {
		return protocol.NewError(protocol.CodeCLIMissing, "the %s CLI is not installed on %s", body.Provider, machine.Name)
	}
	sessions, err := m.st.CountSessions(ctx, store.SessionFilter{MachineID: machine.ID, Provider: body.Provider, Live: true})
	if err != nil {
		return err
	}
	now := m.st.Now()
	key := machine.ID + "/" + body.Provider
	l := &login{
		m: m, id: protocol.NewULID(), relayID: protocol.NewULID(), machineID: machine.ID, machine: machine.Name,
		provider: body.Provider, method: body.Method, startedAt: now.UnixMilli(), expiresAt: now.Add(m.opts.limit).UnixMilli(),
		owner: owner.Login, opened: make(chan struct{}), done: make(chan struct{}), state: StateStarting,
	}
	l.item = protocol.RelayItem{
		RelayID: l.relayID, Kind: protocol.RelayLogin, ReadOnly: true, ExpiresAt: now.Add(m.opts.openWait).UnixMilli(),
		Login: &protocol.LoginRequest{Provider: body.Provider, Method: body.Method},
	}
	m.mu.Lock()
	m.prune()
	if prev, ok := m.byKey[key]; ok && !prev.over() {
		m.mu.Unlock()
		return protocol.NewError(protocol.CodeLoginInProgress, "a sign-in of %s on %s has not finished: continue it or cancel it", body.Provider, machine.Name)
	}
	m.logins[l.id], m.byKey[key] = l, l
	m.mu.Unlock()
	if _, err := m.st.AppendEvent(ctx, store.NewEvent{
		Type: protocol.EventProviderLoginStarted, Actor: store.OwnerActor(owner.Login), Subject: store.Subject{Kind: store.SubjectMachine, ID: machine.ID},
		Data: protocol.ProviderLogin{LoginID: l.id, Provider: l.provider, Method: l.method, Sessions: sessions},
	}); err != nil {
		m.drop(l)
		return err
	}
	go l.run()
	if err := m.poke(context.WithoutCancel(ctx), machine.ID); err != nil {
		l.finish(protocol.LoginFailed, protocol.LoginReasonUnreachable, "The machine could not be asked.", "", store.Actor{})
		return err
	}
	m.log.Info("a provider sign-in started", "machine", machine.Name, "provider", l.provider, "method", l.method)
	protocol.WriteJSON(w, http.StatusCreated, map[string]any{"login": l.view()})
	return nil
}

// drop forgets a login that never started.
func (m *Module) drop(l *login) {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.logins, l.id)
	if key := l.machineID + "/" + l.provider; m.byKey[key] == l {
		delete(m.byKey, key)
	}
}

// prune forgets the logins that finished more than Keep ago. The caller holds m.mu.
func (m *Module) prune() {
	cutoff := m.st.Now().Add(-m.opts.keep).UnixMilli()
	for id, l := range m.logins {
		l.mu.Lock()
		old := l.finishedAt != nil && *l.finishedAt < cutoff
		l.mu.Unlock()
		if !old {
			continue
		}
		delete(m.logins, id)
		if key := l.machineID + "/" + l.provider; m.byKey[key] == l {
			delete(m.byKey, key)
		}
	}
}

// find returns a login of the machine in the route.
func (m *Module) find(r *http.Request) (*login, error) {
	machine, err := m.machine(r.Context(), r.PathValue("id"))
	if err != nil {
		return nil, err
	}
	m.mu.Lock()
	m.prune()
	l, ok := m.logins[r.PathValue("login_id")]
	m.mu.Unlock()
	if !ok || l.machineID != machine.ID {
		return nil, protocol.NewError(protocol.CodeNotFound, "no such sign-in")
	}
	return l, nil
}

func (m *Module) get(w http.ResponseWriter, r *http.Request, _ console.Owner) error {
	l, err := m.find(r)
	if err != nil {
		return err
	}
	protocol.WriteJSON(w, http.StatusOK, map[string]any{"login": l.view()})
	return nil
}

// codeBody is POST …/code. Its field is read once and never kept, logged or answered.
type codeBody struct {
	Code string `json:"code"`
}

func (m *Module) code(w http.ResponseWriter, r *http.Request, _ console.Owner) error {
	l, err := m.find(r)
	if err != nil {
		return err
	}
	var body codeBody
	if err := protocol.DecodeBody(w, r, &body); err != nil {
		return err
	}
	code := strings.TrimSpace(body.Code)
	if !protocol.ValidLoginCode(code) {
		return protocol.Invalid("paste the code the sign-in page shows: 1 to %d characters, with no spaces", protocol.MaxLoginCodeBytes)
	}
	if err := l.submit(r.Context(), code); err != nil {
		return err
	}
	protocol.WriteJSON(w, http.StatusAccepted, map[string]any{"login": l.view()})
	return nil
}

func (m *Module) cancel(w http.ResponseWriter, r *http.Request, owner console.Owner) error {
	l, err := m.find(r)
	if err != nil {
		return err
	}
	l.stop(r.Context(), owner.Login)
	protocol.WriteJSON(w, http.StatusOK, map[string]any{"login": l.view()})
	return nil
}

// refresh asks the machine to check its providers now.
func (m *Module) refresh(w http.ResponseWriter, r *http.Request, _ console.Owner) error {
	ctx := r.Context()
	machine, err := m.machine(ctx, r.PathValue("id"))
	if err != nil {
		return err
	}
	if err := usable(machine); err != nil {
		return err
	}
	c, err := m.acquire(ctx, machine)
	if err != nil {
		return err
	}
	providers, err := c.wait(ctx)
	if err != nil {
		return err
	}
	now := m.st.Now().UnixMilli()
	out := make([]checkedProvider, 0, len(providers))
	for _, p := range providers {
		out = append(out, checkedProvider{Provider: p.Provider, Present: p.Present, Version: p.Version, SignIn: p.SignIn, CheckedAt: &now})
	}
	protocol.WriteJSON(w, http.StatusOK, map[string]any{"providers": out})
	return nil
}

// checkedProvider is a provider CLI as the views show it: never its path.
type checkedProvider struct {
	Provider  string `json:"provider"`
	Present   bool   `json:"present"`
	Version   string `json:"version"`
	SignIn    string `json:"sign_in"`
	CheckedAt *int64 `json:"checked_at"`
}

// report reads the providers of a machine's last report.
func report(machine store.Machine) []protocol.ProviderInfo {
	var rep struct {
		Providers []protocol.ProviderInfo `json:"providers"`
	}
	if len(machine.LastReport) == 0 || json.Unmarshal(machine.LastReport, &rep) != nil {
		return nil
	}
	return rep.Providers
}

// reportWarnings reads the warnings of a machine's last report.
func reportWarnings(machine store.Machine) []string {
	var rep struct {
		Warnings []string `json:"warnings"`
	}
	if len(machine.LastReport) == 0 || json.Unmarshal(machine.LastReport, &rep) != nil {
		return nil
	}
	return rep.Warnings
}

// reportedProvider is one provider of the last report.
func reportedProvider(machine store.Machine, provider string) (protocol.ProviderInfo, bool) {
	for _, p := range report(machine) {
		if p.Provider == provider {
			return p, true
		}
	}
	return protocol.ProviderInfo{}, false
}
