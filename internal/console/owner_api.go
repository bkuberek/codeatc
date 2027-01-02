package console

import (
	"encoding/json"
	"errors"
	"net/http"
	"strconv"

	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/store"
)

// createJoinToken makes a join token for one machine name and answers with the join string, which holds the
// token's secret and is shown once (worker-protocol.md, "Join tokens and the join string").
func (c *Console) createJoinToken(w http.ResponseWriter, r *http.Request, owner Owner) error {
	var req protocol.CreateJoinToken
	if err := protocol.DecodeBody(w, r, &req); err != nil {
		return err
	}
	if err := req.Validate(); err != nil {
		return protocol.Invalid("%s", err)
	}
	base, err := c.cfg.BaseURLFor(r)
	if err != nil {
		return protocol.Invalid("%s", err)
	}
	id, secret := c.st.NewID(), protocol.NewSecret()
	token := protocol.JoinToken(id, secret)
	joinString, err := protocol.JoinString{ConsoleURL: base, Token: token}.Encode()
	if err != nil {
		return err
	}
	grant, err := c.st.CreateJoinGrant(r.Context(), store.JoinGrant{
		ID: id, SecretDigest: protocol.Digest(secret), MachineName: req.MachineName, CreatedBy: owner.Login,
		ExpiresAt: c.nowMs() + req.Lifetime(),
	})
	if err != nil {
		return err
	}
	c.log.Info("join token created", "machine", req.MachineName, "grant", grant.ID, "login", owner.Login)
	protocol.WriteJSON(w, http.StatusCreated, protocol.JoinTokenCreated{ID: grant.ID, JoinString: joinString, ExpiresAt: grant.ExpiresAt})
	return nil
}

// listJoinTokens lists the join tokens that can still be used. It never holds a token or a digest.
func (c *Console) listJoinTokens(w http.ResponseWriter, r *http.Request, _ Owner) error {
	grants, err := c.st.ListOpenJoinGrants(r.Context())
	if err != nil {
		return err
	}
	views := make([]JoinGrantView, 0, len(grants))
	for _, g := range grants {
		views = append(views, JoinGrantView{ID: g.ID, MachineName: g.MachineName, CreatedBy: g.CreatedBy, CreatedAt: g.CreatedAt, ExpiresAt: g.ExpiresAt})
	}
	protocol.WriteJSON(w, http.StatusOK, map[string]any{"join_tokens": views})
	return nil
}

// revokeJoinToken revokes a join token that no machine used.
func (c *Console) revokeJoinToken(w http.ResponseWriter, r *http.Request, owner Owner) error {
	id := r.PathValue("id")
	if err := c.st.RevokeJoinGrant(r.Context(), id, owner.Login); err != nil {
		if errors.Is(err, store.ErrJoinTokenUsed) {
			return protocol.NewError(protocol.CodeJoinTokenUsed, "a machine already registered with this token")
		}
		return err
	}
	protocol.WriteJSON(w, http.StatusOK, protocol.IDResponse{ID: id})
	return nil
}

// revokeMachine revokes a machine: its credential stops working at once, its live sessions end as
// machine_revoked, its watch stream closes and the modules that hold its relays let them go (worker-protocol.md,
// "Revocation").
func (c *Console) revokeMachine(w http.ResponseWriter, r *http.Request, owner Owner) error {
	id := r.PathValue("id")
	if err := c.st.RevokeMachine(r.Context(), id, owner.Login); err != nil {
		return err
	}
	c.lanes.forget(id)
	for _, l := range c.revoked {
		l.MachineRevoked(id)
	}
	c.hub.Poke()
	c.log.Info("machine revoked", "id", id, "login", owner.Login)
	protocol.WriteJSON(w, http.StatusOK, protocol.IDResponse{ID: id})
	return nil
}

// machineViews lists the machines with their live session counts.
func (c *Console) machineViews(r *http.Request, includeRevoked bool) ([]MachineView, error) {
	machines, err := c.st.ListMachines(r.Context(), includeRevoked)
	if err != nil {
		return nil, err
	}
	settings, err := c.st.GetSettings(r.Context())
	if err != nil {
		return nil, err
	}
	roots, err := c.st.MachineWorktreeRoots(r.Context(), machines, settings)
	if err != nil {
		return nil, err
	}
	views := make([]MachineView, 0, len(machines))
	for _, m := range machines {
		live, err := c.st.CountSessions(r.Context(), store.SessionFilter{MachineID: m.ID, Live: true})
		if err != nil {
			return nil, err
		}
		v, err := c.machineWorkerView(r, m, live, settings, roots[m.ID])
		if err != nil {
			return nil, err
		}
		views = append(views, v)
	}
	return views, nil
}

func (c *Console) listMachines(w http.ResponseWriter, r *http.Request, _ Owner) error {
	views, err := c.machineViews(r, queryFlag(r, "include_revoked", false))
	if err != nil {
		return err
	}
	protocol.WriteJSON(w, http.StatusOK, map[string]any{"machines": views})
	return nil
}

func (c *Console) getMachine(w http.ResponseWriter, r *http.Request, _ Owner) error {
	m, err := c.st.GetMachine(r.Context(), r.PathValue("id"))
	if err != nil {
		return err
	}
	live, err := c.st.CountSessions(r.Context(), store.SessionFilter{MachineID: m.ID, Live: true})
	if err != nil {
		return err
	}
	settings, err := c.st.GetSettings(r.Context())
	if err != nil {
		return err
	}
	root, err := c.st.MachineWorktreeRoot(r.Context(), m)
	if err != nil {
		return err
	}
	view, err := c.machineWorkerView(r, m, live, settings, root)
	if err != nil {
		return err
	}
	protocol.WriteJSON(w, http.StatusOK, view)
	return nil
}

func (c *Console) machineWorkerView(r *http.Request, machine store.Machine, live int, settings store.Settings, root string) (MachineView, error) {
	view := machineView(machine, live, settings)
	view.Health = c.machineHealth(machine, view)
	// The root as launches take it: also "" while it overlaps a checkout or folder of the machine.
	view.EffectiveWorktreeRoot = root
	subscriptions, e := c.st.MachineSubscriptions(r.Context())
	if e != nil {
		return view, e
	}
	view.Subscriptions = []store.MachineSubscription{}
	for _, sub := range subscriptions {
		if sub.MachineID == machine.ID {
			view.Subscriptions = append(view.Subscriptions, sub)
		}
	}
	if reported := machine.Checkouts(); len(reported) > 0 {
		labels, err := c.st.RepositoryLabels(r.Context())
		if err != nil {
			return view, err
		}
		for _, rc := range reported {
			label, ok := labels[rc.RepositoryID]
			if !ok || label.ProjectID != rc.ProjectID {
				continue // a project or repository that is gone
			}
			state := rc.State
			if !protocol.ValidCheckoutState(state) {
				state = protocol.CheckoutUnknown
			}
			view.Checkouts = append(view.Checkouts, MachineCheckout{
				ProjectID: rc.ProjectID, Project: label.ProjectSlug, RepositoryID: rc.RepositoryID, Repository: label.Slug,
				Path: rc.Path, State: state, CheckedAt: rc.CheckedAt,
			})
		}
	}
	workers, err := c.st.CountSessions(r.Context(), store.SessionFilter{MachineID: machine.ID, Live: true, Kind: store.KindManaged, CapCounted: true})
	view.LiveWorkers = workers
	return view, err
}

// sessionViews lists sessions with the freshness of their machines applied.
func (c *Console) sessionViews(r *http.Request, f store.SessionFilter) ([]SessionView, error) {
	sessions, err := c.st.ListSessions(r.Context(), f)
	if err != nil {
		return nil, err
	}
	machines, err := c.st.ListMachines(r.Context(), true)
	if err != nil {
		return nil, err
	}
	byID := make(map[string]store.Machine, len(machines))
	for _, m := range machines {
		byID[m.ID] = m
	}
	laneIDs := make([]string, 0, len(sessions))
	for _, s := range sessions {
		laneIDs = append(laneIDs, s.LaneID)
	}
	contexts, err := c.st.LatestContextUse(r.Context(), laneIDs)
	if err != nil {
		return nil, err
	}
	held, err := c.st.HeldDigestCounts(r.Context())
	if err != nil {
		return nil, err
	}
	linkedIDs := make([]string, 0)
	for _, s := range sessions {
		if s.ParentLaneID != nil {
			linkedIDs = append(linkedIDs, *s.ParentLaneID)
		}
		if s.EscalatedFromLaneID != nil {
			linkedIDs = append(linkedIDs, *s.EscalatedFromLaneID)
		}
	}
	handles, err := c.st.SessionHandles(r.Context(), linkedIDs)
	if err != nil {
		return nil, err
	}
	now := c.nowMs()
	views := make([]SessionView, 0, len(sessions))
	for _, s := range sessions {
		v := sessionView(s, byID[s.MachineID], now)
		if s.ParentLaneID != nil {
			if handle, ok := handles[*s.ParentLaneID]; ok {
				v.ParentHandle = &handle
			}
		}
		if s.EscalatedFromLaneID != nil {
			v.EscalatedFrom = handles[*s.EscalatedFromLaneID]
		}
		use, ok := contexts[s.LaneID]
		v.withContext(use, ok)
		v.Held = held[s.LaneID]
		views = append(views, v)
	}
	if err := c.nameStreams(r.Context(), sessions, views); err != nil {
		return nil, err
	}
	if err := c.placeDirectoryLaunches(r.Context(), views, byID); err != nil {
		return nil, err
	}
	return views, nil
}

// listSessions lists sessions, the live ones unless live=0. The filters are machine, project, stream, provider, role, kind,
// state (repeatable), since (a creation time in epoch milliseconds) and limit.
func (c *Console) listSessions(w http.ResponseWriter, r *http.Request, _ Owner) error {
	q := r.URL.Query()
	f := store.SessionFilter{
		MachineID: q.Get("machine"), ProjectID: q.Get("project"), Provider: q.Get("provider"), Role: q.Get("role"),
		Kind: q.Get("kind"), States: q["state"], Live: queryFlag(r, "live", true),
	}
	if named := q.Get("stream"); named != "" {
		id, err := c.streamFilter(r.Context(), named, q.Get("project"))
		if err != nil {
			return err
		}
		f.StreamID = id
	}
	limit, err := queryInt(r, "limit")
	if err != nil {
		return err
	}
	f.Limit = int(limit)
	if f.CreatedSince, err = queryInt(r, "since"); err != nil {
		return err
	}
	views, err := c.sessionViews(r, f)
	if err != nil {
		return err
	}
	protocol.WriteJSON(w, http.StatusOK, map[string]any{"sessions": views})
	return nil
}

// getSessionDetail answers one session with its generations.
func (c *Console) getSessionDetail(w http.ResponseWriter, r *http.Request, _ Owner) error {
	s, err := c.st.GetSession(r.Context(), r.PathValue("lane_id"))
	if err != nil {
		return err
	}
	m, err := c.st.GetMachine(r.Context(), s.MachineID)
	if err != nil {
		return err
	}
	gens, err := c.st.ListGenerations(r.Context(), s.LaneID)
	if err != nil {
		return err
	}
	generations := make([]GenerationView, 0, len(gens))
	for _, g := range gens {
		generations = append(generations, GenerationView{
			Generation: g.Generation, ProviderSessionID: g.ProviderSessionID, StartReason: g.StartReason,
			StartedAt: g.StartedAt, EndedAt: g.EndedAt, EndReason: g.EndReason,
		})
	}
	contexts, err := c.st.LatestContextUse(r.Context(), []string{s.LaneID})
	if err != nil {
		return err
	}
	views := []SessionView{sessionView(s, m, c.nowMs())}
	if s.ParentLaneID != nil {
		parent, err := c.st.GetSession(r.Context(), *s.ParentLaneID)
		if err != nil {
			return err
		}
		views[0].ParentHandle = &parent.Handle
	}
	if s.EscalatedFromLaneID != nil {
		if failed, err := c.st.GetSession(r.Context(), *s.EscalatedFromLaneID); err == nil {
			views[0].EscalatedFrom = failed.Handle
		}
	}
	use, ok := contexts[s.LaneID]
	views[0].withContext(use, ok)
	held, err := c.st.HeldDigestCounts(r.Context())
	if err != nil {
		return err
	}
	views[0].Held = held[s.LaneID]
	if err := c.nameStreams(r.Context(), []store.Session{s}, views); err != nil {
		return err
	}
	if err := c.placeDirectoryLaunches(r.Context(), views, map[string]store.Machine{m.ID: m}); err != nil {
		return err
	}
	detail, err := c.sessionDetail(r.Context(), views[0])
	if err != nil {
		return err
	}
	protocol.WriteJSON(w, http.StatusOK, map[string]any{"session": detail, "generations": generations})
	return nil
}

// listEvents reads the event log after a revision, oldest first. The filters are type, or subject_kind with
// subject_id. The answer names the revision to ask from next and the newest revision of the log.
func (c *Console) listEvents(w http.ResponseWriter, r *http.Request, _ Owner) error {
	q := r.URL.Query()
	after, err := queryInt(r, "after")
	if err != nil {
		return err
	}
	limit, err := queryInt(r, "limit")
	if err != nil {
		return err
	}
	var events []store.Event
	switch {
	case q.Get("type") != "":
		events, err = c.st.EventsOfType(r.Context(), q.Get("type"), after, int(limit))
	case q.Get("subject_kind") != "" && q.Get("subject_id") != "":
		events, err = c.st.EventsForSubject(r.Context(), store.Subject{Kind: q.Get("subject_kind"), ID: q.Get("subject_id")}, after, int(limit))
	default:
		events, err = c.st.EventsAfter(r.Context(), after, int(limit))
	}
	if err != nil {
		return err
	}
	latest, err := c.st.LatestEventRev(r.Context())
	if err != nil {
		return err
	}
	records := make([]protocol.EventRecord, 0, len(events))
	next := after
	for _, e := range events {
		records = append(records, eventRecord(e))
		next = e.Rev
	}
	protocol.WriteJSON(w, http.StatusOK, map[string]any{"events": records, "next": next, "latest": latest})
	return nil
}

// streamEvents is the live feed of the browser: every event after the revision the reader names, as it is
// written, with the revision as the event ID so that a reconnecting reader resumes. A reader that names none
// starts at the newest event. The stream ends with the owner session that opened it.
func (c *Console) streamEvents(w http.ResponseWriter, r *http.Request, _ Owner) error {
	leave := c.hub.BrowserOpened()
	defer leave()
	ctx := r.Context()
	last, ok := lastEventID(r)
	if !ok {
		var err error
		if last, err = c.st.LatestEventRev(ctx); err != nil {
			return err
		}
	}
	out, err := startStream(w)
	if err != nil {
		return nil
	}
	for {
		wake := c.hub.Wait()
		if c.SessionEnded(ctx) {
			return nil
		}
		events, err := c.st.EventsAfter(ctx, last, 100)
		if err != nil {
			c.log.Debug("event stream could not read the log", "error", err)
		}
		for _, e := range events {
			raw, err := json.Marshal(eventRecord(e))
			if err != nil {
				return nil
			}
			frame := []byte("id: " + strconv.FormatInt(e.Rev, 10) + "\nevent: event\ndata: " + string(raw) + "\n\n")
			if out.write(frame) != nil {
				return nil
			}
			last = e.Rev
		}
		if len(events) == 100 {
			continue
		}
		if out.keepalive(c.opts.keepalive, ": still here\n\n") != nil || !c.waitForChange(ctx, wake) {
			return nil
		}
	}
}

// queryFlag reads a boolean query parameter: "0" and "false" are false, anything else present is true.
func queryFlag(r *http.Request, name string, fallback bool) bool {
	raw := r.URL.Query().Get(name)
	switch raw {
	case "":
		return fallback
	case "0", "false":
		return false
	}
	return true
}

// queryInt reads a non-negative integer query parameter, 0 when it is absent.
func queryInt(r *http.Request, name string) (int64, error) {
	raw := r.URL.Query().Get(name)
	if raw == "" {
		return 0, nil
	}
	n, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || n < 0 {
		return 0, protocol.Invalid("%s is a non-negative number", name)
	}
	return n, nil
}
