package schedules

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/bkuberek/codeatc/internal/console"
	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/store"
)

// Pages of runs (schedules.md, "Owner routes").
const (
	detailRuns      = 20
	defaultRunsPage = 100
	maxRunsPage     = 1000
	previewSlots    = 5
)

// scheduleView is a schedule as the routes answer it.
type scheduleView struct {
	protocol.Schedule
}

// names are the machines' names and the projects' slugs the views show beside the IDs an action stores.
type names struct {
	machines map[string]string
	projects map[string]string
}

func (m *Module) names(ctx context.Context) (names, error) {
	out := names{machines: map[string]string{}, projects: map[string]string{}}
	machines, err := m.st.ListMachines(ctx, true)
	if err != nil {
		return out, err
	}
	for _, mc := range machines {
		out.machines[mc.ID] = mc.Name
	}
	projects, err := m.st.ListProjects(ctx, true)
	if err != nil {
		return out, err
	}
	for _, p := range projects {
		out.projects[p.ID] = p.Slug
	}
	return out, nil
}

// view is a schedule as the owner's routes answer it.
func view(s store.ListedSchedule, zone string, n names) scheduleView {
	action, err := protocol.DecodeAction(s.Action)
	if err != nil {
		action = map[string]any{}
	}
	if id, ok := action["machine"].(string); ok {
		action["machine_name"] = n.machines[id]
	}
	if id, ok := action["project"].(string); ok {
		action["project_slug"] = n.projects[id]
	}
	out := scheduleView{Schedule: protocol.Schedule{
		ID: s.ID, Name: s.Name, Cron: s.Cron, At: s.RunAt, TimeZone: zone, Action: action, Paused: s.Paused,
		NextRunAt: s.NextRunAt, LastRunAt: s.LastRunAt, LastOutcome: s.LastOutcome, LastReason: s.LastReason,
		CreatedAt: s.CreatedAt, UpdatedAt: s.UpdatedAt,
	}}
	if s.Cron != nil {
		out.TimingText = TimingText(*s.Cron)
	} else if s.RunAt != nil {
		out.TimingText = "Once, at " + time.UnixMilli(*s.RunAt).In(store.LoadZone(zone)).Format("2006-01-02 15:04 MST")
	}
	return out
}

// redacted is a view as the machine routes answer it: no body and no prompt, their sizes in their place.
func redacted(v scheduleView) scheduleView {
	v.Action = protocol.RedactAction(v.Action)
	return v
}

func runView(r store.ScheduleRun) protocol.ScheduleRun {
	out := protocol.ScheduleRun{
		ID: r.ID, ScheduleID: r.ScheduleID, Trigger: r.Trigger, DueAt: r.DueAt, FiredAt: r.FiredAt, Outcome: r.Outcome,
		Reason: r.Reason, Detail: r.Detail, LaneID: r.LaneID, LaunchID: r.LaunchID, MessageIDs: []string{},
	}
	if r.MessageIDs != nil {
		_ = json.Unmarshal([]byte(*r.MessageIDs), &out.MessageIDs)
	}
	return out
}

func runViews(runs []store.ScheduleRun) []protocol.ScheduleRun {
	out := make([]protocol.ScheduleRun, 0, len(runs))
	for _, r := range runs {
		out = append(out, runView(r))
	}
	return out
}

// list is the answer of the lists: every schedule by name, in the zone.
func (m *Module) list(ctx context.Context, redact bool) (map[string]any, error) {
	_, zone, err := m.zone(ctx)
	if err != nil {
		return nil, err
	}
	rows, err := m.st.ListSchedules(ctx)
	if err != nil {
		return nil, err
	}
	n, err := m.names(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]scheduleView, 0, len(rows))
	for _, s := range rows {
		v := view(s, zone, n)
		if redact {
			v = redacted(v)
		}
		out = append(out, v)
	}
	return map[string]any{"schedules": out, "time_zone": zone}, nil
}

// load reads a schedule by ID or name; 404 when there is none.
func (m *Module) load(ctx context.Context, ref string) (store.ListedSchedule, error) {
	s, err := m.st.GetListedSchedule(ctx, ref)
	if errors.Is(err, store.ErrNotFound) {
		return s, protocol.NewError(protocol.CodeNotFound, "there is no schedule %s", ref)
	}
	return s, err
}

// detail is a schedule with its newest runs.
func (m *Module) detail(ctx context.Context, ref string, runs int, redact bool) (map[string]any, error) {
	s, err := m.load(ctx, ref)
	if err != nil {
		return nil, err
	}
	_, zone, err := m.zone(ctx)
	if err != nil {
		return nil, err
	}
	n, err := m.names(ctx)
	if err != nil {
		return nil, err
	}
	rows, err := m.st.ScheduleRuns(ctx, s.ID, runs, nil)
	if err != nil {
		return nil, err
	}
	v := view(s, zone, n)
	if redact {
		v = redacted(v)
	}
	return map[string]any{"schedule": v, "runs": runViews(rows)}, nil
}

// answer is one schedule as the changing routes answer it.
func (m *Module) answer(ctx context.Context, w http.ResponseWriter, status int, id string) error {
	s, err := m.load(ctx, id)
	if err != nil {
		return err
	}
	_, zone, err := m.zone(ctx)
	if err != nil {
		return err
	}
	n, err := m.names(ctx)
	if err != nil {
		return err
	}
	protocol.WriteJSON(w, status, map[string]any{"schedule": view(s, zone, n)})
	return nil
}

func (m *Module) getSchedules(w http.ResponseWriter, r *http.Request, _ console.Owner) error {
	out, err := m.list(r.Context(), false)
	if err != nil {
		return err
	}
	protocol.WriteJSON(w, http.StatusOK, out)
	return nil
}

func (m *Module) getSchedule(w http.ResponseWriter, r *http.Request, _ console.Owner) error {
	out, err := m.detail(r.Context(), r.PathValue("schedule"), detailRuns, false)
	if err != nil {
		return err
	}
	protocol.WriteJSON(w, http.StatusOK, out)
	return nil
}

// getRuns is a page of a schedule's runs, newest first; next is the cursor of the following page.
func (m *Module) getRuns(w http.ResponseWriter, r *http.Request, _ console.Owner) error {
	ctx := r.Context()
	s, err := m.load(ctx, r.PathValue("schedule"))
	if err != nil {
		return err
	}
	limit := defaultRunsPage
	if v := r.URL.Query().Get("limit"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 || n > maxRunsPage {
			return protocol.Invalid("limit is from 1 to %d", maxRunsPage)
		}
		limit = n
	}
	var after *store.ScheduleRunCursor
	if v := r.URL.Query().Get("cursor"); v != "" {
		c, ok := decodeCursor(v)
		if !ok {
			return protocol.Invalid("cursor is the next of an earlier page")
		}
		after = &c
	}
	rows, err := m.st.ScheduleRuns(ctx, s.ID, limit+1, after)
	if err != nil {
		return err
	}
	next := ""
	if len(rows) > limit {
		rows = rows[:limit]
		last := rows[len(rows)-1]
		next = encodeCursor(store.ScheduleRunCursor{DueAt: last.DueAt, ID: last.ID})
	}
	protocol.WriteJSON(w, http.StatusOK, protocol.ScheduleRuns{Runs: runViews(rows), Next: next})
	return nil
}

func encodeCursor(c store.ScheduleRunCursor) string {
	return base64.RawURLEncoding.EncodeToString([]byte(strconv.FormatInt(c.DueAt, 10) + "." + c.ID))
}

func decodeCursor(s string) (store.ScheduleRunCursor, bool) {
	raw, err := base64.RawURLEncoding.DecodeString(s)
	if err != nil {
		return store.ScheduleRunCursor{}, false
	}
	at, id, ok := strings.Cut(string(raw), ".")
	n, err := strconv.ParseInt(at, 10, 64)
	if !ok || err != nil || !protocol.ValidULID(id) {
		return store.ScheduleRunCursor{}, false
	}
	return store.ScheduleRunCursor{DueAt: n, ID: id}, true
}

// timingIn is the timing of a body: exactly one of cron and at.
type timingIn struct {
	Cron *string `json:"cron"`
	At   *string `json:"at"`
}

// parse checks the timing and answers what the schedule stores: the expression, or the instant.
func (t timingIn) parse(loc *time.Location, now time.Time) (cron string, at *int64, timing Timing, err error) {
	switch {
	case (t.Cron == nil) == (t.At == nil):
		return "", nil, nil, protocol.Invalid("a schedule has exactly one of cron and at")
	case t.Cron != nil:
		timing, err = ParseCron(*t.Cron, loc)
		return strings.TrimSpace(*t.Cron), nil, timing, err
	}
	instantAt, err := ParseAt(*t.At, loc, now)
	if err != nil {
		return "", nil, nil, err
	}
	millis := instantAt.UnixMilli()
	return "", &millis, onceTiming{at: instantAt}, nil
}

func (m *Module) postPreview(w http.ResponseWriter, r *http.Request, _ console.Owner) error {
	var in timingIn
	if err := protocol.DecodeBody(w, r, &in); err != nil {
		return err
	}
	loc, zone, err := m.zone(r.Context())
	if err != nil {
		return err
	}
	now := m.now()
	cron, _, timing, err := in.parse(loc, now)
	if err != nil {
		return err
	}
	next := []int64{}
	for t := now; len(next) < previewSlots; {
		if t = timing.Next(t); t.IsZero() {
			break
		}
		next = append(next, t.UnixMilli())
	}
	text := ""
	if cron != "" {
		text = TimingText(cron)
	} else if len(next) > 0 {
		text = "Once, at " + time.UnixMilli(next[0]).In(loc).Format("2006-01-02 15:04 MST")
	}
	protocol.WriteJSON(w, http.StatusOK, map[string]any{"time_zone": zone, "timing_text": text, "next": next})
	return nil
}

// createBody is the body of POST /v1/schedules.
type createBody struct {
	Name   string          `json:"name"`
	Cron   *string         `json:"cron"`
	At     *string         `json:"at"`
	Action json.RawMessage `json:"action"`
	Paused bool            `json:"paused"`
}

func checkName(name string) error {
	if err := protocol.ValidHandle(name); err != nil {
		return protocol.Invalid("name is 1 to 64 lowercase letters, digits and -, starting and ending with a letter or digit")
	}
	return nil
}

// ownerFields reads the owner's action object, refusing the fields only the console writes.
func ownerFields(raw json.RawMessage, kind string) (fields, error) {
	f, err := decodeFields(raw)
	if err != nil {
		return nil, err
	}
	if kind == "" {
		kind = f.str("kind")
	}
	allowed, ok := actionFields[kind]
	if !ok {
		return nil, protocol.Invalid("action.kind is send, launch, coordinator or resume")
	}
	if _, ok := f["override"]; ok {
		// Only the owner's own launch from the console goes over a machine's safeties; a schedule runs when the owner
		// is not there to choose (terminal.md, "Owner override").
		return nil, protocol.NewError(protocol.CodeForbidden, "a schedule cannot launch over a machine's safeties: only the owner's own launch from the console can")
	}
	for k := range f {
		if !contains(allowed, k) && k != "machine_name" && k != "project_slug" {
			return nil, protocol.Invalid("a %s action has no field %s", kind, k)
		}
	}
	delete(f, "machine_name")
	delete(f, "project_slug")
	return f, nil
}

func contains(list []string, s string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
}

func (m *Module) postSchedule(w http.ResponseWriter, r *http.Request, owner console.Owner) error {
	ctx := r.Context()
	var in createBody
	if err := protocol.DecodeBody(w, r, &in); err != nil {
		return err
	}
	if err := checkName(in.Name); err != nil {
		return err
	}
	loc, _, err := m.zone(ctx)
	if err != nil {
		return err
	}
	now := m.now()
	cron, at, timing, err := timingIn{Cron: in.Cron, At: in.At}.parse(loc, now)
	if err != nil {
		return err
	}
	f, err := ownerFields(in.Action, "")
	if err != nil {
		return err
	}
	if f, err = m.normalize(ctx, m.st.Queries, f); err != nil {
		return err
	}
	var next *int64
	if !in.Paused {
		next = instant(timing.Next(now))
	}
	changes := map[string]any{"name": in.Name, "paused": in.Paused, "action": recordedAction(f)}
	if cron != "" {
		changes["cron"] = cron
	} else {
		changes["at"] = *at
	}
	s, err := m.st.CreateSchedule(ctx, store.NewSchedule{
		Name: in.Name, Cron: cron, RunAt: at, Action: f.raw(), Paused: in.Paused, NextRunAt: next,
	}, changes, store.OwnerActor(owner.Login))
	if err != nil {
		return nameTaken(err)
	}
	m.Poke()
	return m.answer(ctx, w, http.StatusCreated, s.ID)
}

func nameTaken(err error) error {
	if errors.Is(err, store.ErrNameTaken) {
		return protocol.NewError(protocol.CodeNameTaken, "a schedule has this name: pick another")
	}
	return err
}

// recordedAction is an action as the events record it: a body or a prompt as its size only.
func recordedAction(f fields) map[string]any {
	out := map[string]any{}
	for k, raw := range f {
		switch k {
		case "body", "prompt":
			var s string
			_ = json.Unmarshal(raw, &s)
			out[k+"_bytes"] = len(s)
		default:
			var v any
			_ = json.Unmarshal(raw, &v)
			out[k] = v
		}
	}
	return out
}

// patchBody is the body of PATCH /v1/schedules/{schedule}: each field present changes.
type patchBody struct {
	Name   *string         `json:"name"`
	Cron   *string         `json:"cron"`
	At     *string         `json:"at"`
	Action json.RawMessage `json:"action"`
}

// patchSchedule reads the row, decides what changes and writes it in one transaction, which holds the events lock
// and the row's lock: a change that commits between a read and the write cannot make the no-change check skip an
// update or compute the next run in a zone that has changed (schedules.md, "Routes").
func (m *Module) patchSchedule(w http.ResponseWriter, r *http.Request, owner console.Owner) error {
	ctx := r.Context()
	var in patchBody
	if err := protocol.DecodeBody(w, r, &in); err != nil {
		return err
	}
	if m.beforePatchTx != nil {
		m.beforePatchTx()
	}
	var id string
	var wrote bool
	err := m.st.InTx(ctx, func(ctx context.Context, tx *store.Tx) error {
		wrote = false
		found, err := tx.GetSchedule(ctx, r.PathValue("schedule"))
		if errors.Is(err, store.ErrNotFound) {
			return protocol.NewError(protocol.CodeNotFound, "there is no schedule %s", r.PathValue("schedule"))
		}
		if err != nil {
			return err
		}
		cur, err := tx.LockSchedule(ctx, found.ID)
		if err != nil {
			return err
		}
		id = cur.ID
		wrote, err = m.patchIn(ctx, tx, cur, in, owner)
		return err
	})
	if err != nil {
		return nameTaken(err)
	}
	if wrote {
		m.Poke()
	}
	return m.answer(ctx, w, http.StatusOK, id)
}

// patchIn works out the change of a locked schedule and writes it, and says whether it wrote; a change that changes nothing writes nothing.
func (m *Module) patchIn(ctx context.Context, tx *store.Tx, cur store.Schedule, in patchBody, owner console.Owner) (bool, error) {
	var u store.ScheduleUpdate
	changes := map[string]any{}
	if in.Name != nil && *in.Name != cur.Name {
		if err := checkName(*in.Name); err != nil {
			return false, err
		}
		u.Name, changes["name"] = in.Name, *in.Name
	}
	zone, err := tx.TimeZoneNow(ctx)
	if err != nil {
		return false, err
	}
	loc := store.LoadZone(zone)
	now := m.now()
	if in.Cron != nil || in.At != nil {
		cron, at, _, err := timingIn{Cron: in.Cron, At: in.At}.parse(loc, now)
		if err != nil {
			return false, err
		}
		if cron != deref(cur.Cron) || (at != nil && (cur.RunAt == nil || *at != *cur.RunAt)) {
			u.Timing, u.Cron, u.RunAt = true, cron, at
			if cron != "" {
				changes["cron"], changes["at"] = cron, nil
			} else {
				changes["at"], changes["cron"] = *at, nil
			}
			// The store computes the next run from the row it locks, so a pause that commits after this read leaves
			// none, and the zone is the one stored then.
			u.Next = nextAfter(now)
		}
	}
	if len(in.Action) > 0 && string(in.Action) != "null" {
		kind := ""
		if a, err := decodeFields(cur.Action); err == nil {
			kind = a.str("kind")
		}
		patch, err := ownerFields(in.Action, kind)
		if err != nil {
			return false, err
		}
		merged, err := mergeAction(cur.Action, patch)
		if err != nil {
			return false, err
		}
		if merged, err = m.normalize(ctx, tx.Queries, merged); err != nil {
			return false, err
		}
		if raw := merged.raw(); !sameJSON(raw, cur.Action) {
			u.Action = raw
			changes["action"] = recordedChange(cur.Action, merged)
		}
	}
	if len(changes) == 0 {
		return false, nil
	}
	_, err = tx.UpdateSchedule(ctx, cur.ID, u, changes, store.OwnerActor(owner.Login))
	return err == nil, err
}

// recordedChange is the fields of the action that changed, as the events record them.
func recordedChange(before json.RawMessage, after fields) map[string]any {
	old, _ := decodeFields(before)
	changed := fields{}
	for k, v := range after {
		if !sameJSON(old[k], v) {
			changed[k] = v
		}
	}
	out := recordedAction(changed)
	for k := range old {
		if _, ok := after[k]; !ok {
			out[k] = nil
		}
	}
	return out
}

func sameJSON(a, b json.RawMessage) bool {
	var x, y any
	if json.Unmarshal(a, &x) != nil || json.Unmarshal(b, &y) != nil {
		return string(a) == string(b)
	}
	ax, _ := json.Marshal(x)
	by, _ := json.Marshal(y)
	return string(ax) == string(by)
}

func (m *Module) postPause(w http.ResponseWriter, r *http.Request, owner console.Owner) error {
	return m.setPaused(w, r, owner, true)
}

func (m *Module) postResume(w http.ResponseWriter, r *http.Request, owner console.Owner) error {
	return m.setPaused(w, r, owner, false)
}

// setPaused pauses or resumes a schedule. Resuming sets the next run to the first slot after now, so the slots of
// the pause are neither run nor missed; a once-schedule whose instant has passed resumes with none.
func (m *Module) setPaused(w http.ResponseWriter, r *http.Request, owner console.Owner, paused bool) error {
	ctx := r.Context()
	s, err := m.load(ctx, r.PathValue("schedule"))
	if err != nil {
		return err
	}
	var next store.NextRun
	if !paused {
		// From the timing and the zone the store locks, not those read here: an edit that commits in between wins.
		next = nextAfter(m.now())
	}
	if _, changed, err := m.st.SetSchedulePaused(ctx, s.ID, paused, next, "", store.OwnerActor(owner.Login)); err != nil {
		return err
	} else if changed {
		m.Poke()
	}
	return m.answer(ctx, w, http.StatusOK, s.ID)
}

func (m *Module) postRun(w http.ResponseWriter, r *http.Request, owner console.Owner) error {
	ctx := r.Context()
	s, err := m.load(ctx, r.PathValue("schedule"))
	if err != nil {
		return err
	}
	run, err := m.runNow(ctx, s.ID, store.OwnerActor(owner.Login))
	if err != nil {
		return err
	}
	protocol.WriteJSON(w, http.StatusOK, map[string]any{"run": runView(run)})
	return nil
}

func (m *Module) deleteSchedule(w http.ResponseWriter, r *http.Request, owner console.Owner) error {
	ctx := r.Context()
	s, err := m.load(ctx, r.PathValue("schedule"))
	if err != nil {
		return err
	}
	if err := m.st.DeleteSchedule(ctx, s.ID, store.OwnerActor(owner.Login)); err != nil {
		return err
	}
	m.Poke()
	protocol.WriteJSON(w, http.StatusOK, map[string]any{"id": s.ID})
	return nil
}

// getMachineSchedules is `atc schedule list` and atc_schedules: the list, without bodies and prompts. It acts as no
// one.
func (m *Module) getMachineSchedules(w http.ResponseWriter, r *http.Request, _ store.Machine) error {
	out, err := m.list(r.Context(), true)
	if err != nil {
		return err
	}
	protocol.WriteJSON(w, http.StatusOK, out)
	return nil
}

// getMachineSchedule is `atc schedule show` and atc_schedules with a schedule: it and its newest runs (20 by
// default, at most 100), without its body or prompt.
func (m *Module) getMachineSchedule(w http.ResponseWriter, r *http.Request, _ store.Machine) error {
	runs := protocol.DefaultScheduleRuns
	if v := r.URL.Query().Get("runs"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 || n > protocol.MaxScheduleRuns {
			return protocol.Invalid("runs is from 1 to %d", protocol.MaxScheduleRuns)
		}
		runs = n
	}
	out, err := m.detail(r.Context(), r.PathValue("schedule"), runs, true)
	if err != nil {
		return err
	}
	protocol.WriteJSON(w, http.StatusOK, out)
	return nil
}

// nextAfter is the store's computation of a schedule's next run: the first slot of its locked timing after now.
func nextAfter(now time.Time) store.NextRun {
	return func(s store.Schedule, loc *time.Location) (*int64, error) {
		timing, err := timingOf(s, loc)
		if err != nil {
			return nil, err
		}
		return instant(timing.Next(now)), nil
	}
}
