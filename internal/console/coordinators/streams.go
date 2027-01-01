package coordinators

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"net/http"

	"github.com/bkuberek/codeatc/internal/console"
	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/store"
)

// The owner's routes of a project's workstreams (work.md, "Owner routes"). {stream} is a stream's ID or its slug
// within the project. Starting, adopting and releasing a stream's coordinator are in stream_coordinators.go.
const (
	PathStreams = "/v1/projects/{project}/streams"
	PathStream  = "/v1/projects/{project}/streams/{stream}"
	// PathStreamSkip adds a Linear project to the project's stream_skip: the Work page's Dismiss of a proposal.
	PathStreamSkip = "/v1/projects/{project}/stream-skip"
)

// StreamView is a stream as the owner's API answers it: its row, with its scope and notes as objects.
type StreamView struct {
	ID                 string           `json:"id"`
	ProjectID          string           `json:"project_id"`
	Slug               string           `json:"slug"`
	Name               string           `json:"name"`
	Position           int              `json:"position"`
	Scope              StreamScopeView  `json:"scope"`
	Paths              []string         `json:"paths"`
	Notes              *StreamNotesView `json:"notes"`
	MaxWorkers         *int             `json:"max_workers"`
	Lead               string           `json:"lead"`
	CoordinatorLaneID  *string          `json:"coordinator_lane_id"`
	CoordinatorAdopted bool             `json:"coordinator_adopted"`
	// Address is coordinator:<project>/<stream> and Broadcast project:<project>/<stream> (messaging.md, "Addressing").
	Address   string `json:"address"`
	Broadcast string `json:"broadcast"`
	// LiveCoordinator is the handle that answers Address now: the stream's live coordinator, else the project's; empty
	// while neither is live. Sessions are the stream's live sessions, oldest first.
	// State is the state of the coordinator session the stream names, ended once it ended; empty when it names none.
	State           string              `json:"state"`
	LiveCoordinator string              `json:"live_coordinator"`
	Sessions        []StreamSessionView `json:"sessions"`
	CreatedAt       int64               `json:"created_at"`
	UpdatedAt       int64               `json:"updated_at"`
}

// StreamSessionView is one live session of a stream.
type StreamSessionView struct {
	LaneID string `json:"lane_id"`
	Handle string `json:"handle"`
	Role   string `json:"role"`
	State  string `json:"state"`
}

// StreamScopeView is a stream's scope: its kind, and the tracker project's ID or the label.
type StreamScopeView struct {
	Kind string `json:"kind"`
	Ref  string `json:"ref,omitempty"`
}

// StreamNotesView is a stream's notes file: a repository's or folder's slug, and the file relative to it.
type StreamNotesView struct {
	Root string `json:"root"`
	Path string `json:"path"`
}

// streamView renders one stream of the project p, with the project's live sessions.
func streamView(p store.Project, s store.Stream, live []store.Session) StreamView {
	v := StreamView{
		Address: protocol.StreamCoordinatorAddress(p.Slug, s.Slug), Broadcast: protocol.StreamProjectAddress(p.Slug, s.Slug), Sessions: []StreamSessionView{},
		ID: s.ID, ProjectID: s.ProjectID, Slug: s.Slug, Name: s.Name, Position: s.Position,
		Scope: StreamScopeView{Kind: s.ScopeKind, Ref: deref(s.ScopeRef)}, Paths: nonNilStrings(s.Paths), MaxWorkers: s.MaxWorkers,
		Lead: s.Lead, CoordinatorLaneID: s.CoordinatorLaneID, CoordinatorAdopted: s.CoordinatorAdopted, CreatedAt: s.CreatedAt, UpdatedAt: s.UpdatedAt,
	}
	if s.NotesRoot != nil && s.NotesPath != nil {
		v.Notes = &StreamNotesView{Root: *s.NotesRoot, Path: *s.NotesPath}
	}
	// The coordinator that answers the stream's address: the one the stream names, else its own live coordinator, else
	// the project's (messaging.md, "Addressing").
	var own, project string
	for _, session := range live {
		if session.ProjectID == nil || *session.ProjectID != p.ID {
			continue
		}
		coordinated := session.CoordinatedStream(p)
		switch {
		case s.CoordinatorLaneID != nil && session.LaneID == *s.CoordinatorLaneID:
			v.LiveCoordinator = session.Handle
		case session.StreamID != nil && *session.StreamID == s.ID:
			v.Sessions = append(v.Sessions, StreamSessionView{LaneID: session.LaneID, Handle: session.Handle, Role: session.Role, State: session.State})
			if coordinated == s.ID && own == "" {
				own = session.Handle
			}
		}
		if session.Role == store.RoleCoordinator && coordinated == "" && (project == "" || p.CoordinatorLaneID != nil && session.LaneID == *p.CoordinatorLaneID) {
			project = session.Handle
		}
	}
	v.LiveCoordinator = cmp.Or(v.LiveCoordinator, own, project)
	if s.CoordinatorLaneID != nil {
		v.State = store.StateEnded
		for _, session := range live {
			if session.LaneID == *s.CoordinatorLaneID {
				v.State = session.State
			}
		}
	}
	return v
}

// streamViews renders the streams of the projects, by project, in one read.
func (m *Module) streamViews(ctx context.Context, projects []store.Project) (map[string][]StreamView, error) {
	out := map[string][]StreamView{}
	ids := make([]string, 0, len(projects))
	for _, p := range projects {
		ids = append(ids, p.ID)
	}
	streams, err := m.st.ListStreams(ctx, ids...)
	if err != nil {
		return nil, err
	}
	if len(streams) == 0 {
		return out, nil
	}
	live, err := m.st.ListSessions(ctx, store.SessionFilter{Live: true, Limit: 1000})
	if err != nil {
		return nil, err
	}
	byID := make(map[string]store.Project, len(projects))
	for _, p := range projects {
		byID[p.ID] = p
	}
	for _, s := range streams {
		out[s.ProjectID] = append(out[s.ProjectID], streamView(byID[s.ProjectID], s, live))
	}
	return out, nil
}

// streamInput is the body of a stream's creation and of its edit. A nil field is left as it is, or takes its
// default at creation.
type streamInput struct {
	Slug       *string          `json:"slug"`
	Name       *string          `json:"name"`
	Scope      *StreamScopeView `json:"scope"`
	Paths      *[]string        `json:"paths"`
	Notes      json.RawMessage  `json:"notes"`
	MaxWorkers json.RawMessage  `json:"max_workers"`
	Lead       *string          `json:"lead"`
	Position   *int             `json:"position"`
	// What the console writes, refused in a body.
	CoordinatorLaneID  *json.RawMessage `json:"coordinator_lane_id"`
	CoordinatorAdopted *json.RawMessage `json:"coordinator_adopted"`
}

// notes reads the body's notes: absent is nil; null is none (both ""); else {"root", "path"}.
func (in streamInput) notes() (*StreamNotesView, error) {
	if len(in.Notes) == 0 {
		return nil, nil
	}
	if string(in.Notes) == "null" {
		return &StreamNotesView{}, nil
	}
	var n StreamNotesView
	if err := json.Unmarshal(in.Notes, &n); err != nil {
		return nil, protocol.Invalid(`notes is {"root", "path"}: a repository or folder of the project and a .md file in it`)
	}
	return &n, nil
}

// maxWorkers reads the body's max_workers: absent changes nothing; null clears it; else a number.
func (in streamInput) maxWorkers() (value *int, unset bool, err error) {
	switch {
	case len(in.MaxWorkers) == 0:
		return nil, false, nil
	case string(in.MaxWorkers) == "null":
		return nil, true, nil
	}
	var n int
	if err := json.Unmarshal(in.MaxWorkers, &n); err != nil {
		return nil, false, protocol.Invalid("max_workers is a whole number from 0 to the %s setting, or null for the project's cap alone", store.SettingProjectWorkerCapMax)
	}
	return &n, false, nil
}

// streamOf finds the live project and the stream a route names.
func (m *Module) streamOf(r *http.Request) (store.Project, store.Stream, error) {
	p, err := m.liveProject(r.Context(), r.PathValue("project"))
	if err != nil {
		return p, store.Stream{}, err
	}
	s, err := m.st.FindStream(r.Context(), p.ID, r.PathValue("stream"))
	if errors.Is(err, store.ErrNotFound) {
		return p, s, protocol.NewError(protocol.CodeNotFound, "the project %s has no stream %s", p.Slug, r.PathValue("stream"))
	}
	return p, s, err
}

// writeStream answers {"stream": ...}, read again.
func (m *Module) writeStream(w http.ResponseWriter, r *http.Request, status int, p store.Project, id string) error {
	s, err := m.st.FindStream(r.Context(), p.ID, id)
	if err != nil {
		return err
	}
	live, err := m.st.ListSessions(r.Context(), store.SessionFilter{Live: true, ProjectID: p.ID, Limit: 1000})
	if err != nil {
		return err
	}
	protocol.WriteJSON(w, status, map[string]any{"stream": streamView(p, s, live)})
	return nil
}

// listStreams is `GET /v1/projects/{project}/streams`: the project's streams in their order.
func (m *Module) listStreams(w http.ResponseWriter, r *http.Request, _ console.Owner) error {
	ctx := r.Context()
	p, err := m.liveProject(ctx, r.PathValue("project"))
	if err != nil {
		return err
	}
	views, err := m.streamViews(ctx, []store.Project{p})
	if err != nil {
		return err
	}
	list := views[p.ID]
	if list == nil {
		list = []StreamView{}
	}
	protocol.WriteJSON(w, http.StatusOK, map[string]any{"streams": list})
	return nil
}

// getStream is `GET /v1/projects/{project}/streams/{stream}`.
func (m *Module) getStream(w http.ResponseWriter, r *http.Request, _ console.Owner) error {
	p, s, err := m.streamOf(r)
	if err != nil {
		return err
	}
	return m.writeStream(w, r, http.StatusOK, p, s.ID)
}

// createStream is `POST /v1/projects/{project}/streams`, the browser's only: name and a scope or paths are required.
func (m *Module) createStream(w http.ResponseWriter, r *http.Request, owner console.Owner) error {
	var in streamInput
	if err := protocol.DecodeBody(w, r, &in); err != nil {
		return err
	}
	switch {
	case in.CoordinatorLaneID != nil || in.CoordinatorAdopted != nil:
		return protocol.Invalid("a stream's coordinator is started or adopted, not written")
	case in.Name == nil || in.Scope == nil && in.Paths == nil:
		return protocol.Invalid("a stream names its name, and its scope or its paths")
	}
	ctx := r.Context()
	p, err := m.liveProject(ctx, r.PathValue("project"))
	if err != nil {
		return err
	}
	n := store.NewStream{Slug: deref(in.Slug), Name: *in.Name, Lead: deref(in.Lead), Position: in.Position}
	if in.Scope != nil {
		n.ScopeKind, n.ScopeRef = in.Scope.Kind, in.Scope.Ref
	}
	if in.Paths != nil {
		n.Paths = *in.Paths
	}
	notes, err := in.notes()
	if err != nil {
		return err
	}
	if notes != nil {
		n.NotesRoot, n.NotesPath = notes.Root, notes.Path
	}
	if n.MaxWorkers, _, err = in.maxWorkers(); err != nil {
		return err
	}
	created, err := m.st.CreateStream(ctx, p.ID, n, store.OwnerActor(owner.Login))
	if err != nil {
		return err
	}
	m.hub.Poke()
	return m.writeStream(w, r, http.StatusCreated, p, created.ID)
}

// updateStream is `PATCH /v1/projects/{project}/streams/{stream}`, the browser's only.
func (m *Module) updateStream(w http.ResponseWriter, r *http.Request, owner console.Owner) error {
	var in streamInput
	if err := protocol.DecodeBody(w, r, &in); err != nil {
		return err
	}
	switch {
	case in.Slug != nil:
		return protocol.Invalid("a stream's slug cannot change: addresses and sessions name it")
	case in.CoordinatorLaneID != nil || in.CoordinatorAdopted != nil:
		return protocol.Invalid("a stream's coordinator is started, adopted or released, not written")
	}
	p, s, err := m.streamOf(r)
	if err != nil {
		return err
	}
	u := store.StreamUpdate{Name: in.Name, Paths: in.Paths, Lead: in.Lead, Position: in.Position}
	if in.Scope != nil {
		u.ScopeKind, u.ScopeRef = &in.Scope.Kind, &in.Scope.Ref
	}
	notes, err := in.notes()
	if err != nil {
		return err
	}
	if notes != nil {
		u.NotesRoot, u.NotesPath = &notes.Root, &notes.Path
	}
	if u.MaxWorkers, u.ClearMaxWorkers, err = in.maxWorkers(); err != nil {
		return err
	}
	if _, err := m.st.UpdateStream(r.Context(), s.ID, u, owner.Login); err != nil {
		return err
	}
	m.hub.Poke()
	return m.writeStream(w, r, http.StatusOK, p, s.ID)
}

// removeStream is `DELETE /v1/projects/{project}/streams/{stream}`. A stream with a live session is stream_in_use.
func (m *Module) removeStream(w http.ResponseWriter, r *http.Request, owner console.Owner) error {
	_, s, err := m.streamOf(r)
	if err != nil {
		return err
	}
	if err := m.st.DeleteStream(r.Context(), s.ID, owner.Login); err != nil {
		return err
	}
	m.hub.Poke()
	protocol.WriteJSON(w, http.StatusOK, map[string]string{"id": s.ID})
	return nil
}

// skipTrackerProject is `POST /v1/projects/{project}/stream-skip`, `{"id"}`: Dismiss of a Linear project the Work
// page proposes. It answers the list; a full list is stream_skip_full.
func (m *Module) skipTrackerProject(w http.ResponseWriter, r *http.Request, owner console.Owner) error {
	var in struct {
		ID string `json:"id"`
	}
	if err := protocol.DecodeBody(w, r, &in); err != nil {
		return err
	}
	p, err := m.project(r.Context(), r.PathValue("project"))
	if err != nil {
		return err
	}
	p, err = m.st.SkipTrackerProject(r.Context(), p.ID, in.ID, owner.Login)
	if err != nil {
		return err
	}
	m.hub.Poke()
	protocol.WriteJSON(w, http.StatusOK, map[string]any{"stream_skip": nonNilStrings(p.StreamSkip)})
	return nil
}

// nonNilStrings is a list as JSON shows it: [] for none.
func nonNilStrings(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}

// launchStream is the stream a coordinator's atc_launch goes into (coordinators.md, "Streams"), checked before the
// limits, before an approval is made and before a launch is queued; the terminal's launch settles it again. A stream
// the project does not have is 404 not_found. The project's coordinator launches into the stream it names, or none; a
// stream's coordinator launches into its own, which an omitted stream means, and naming another is 403 forbidden.
func (m *Module) launchStream(ctx context.Context, coordinator store.Session, p store.Project, named string) (string, error) {
	own := coordinator.CoordinatedStream(p)
	if named == "" {
		return own, nil
	}
	s, err := m.st.FindStream(ctx, p.ID, named)
	if errors.Is(err, store.ErrNotFound) {
		return "", protocol.NewError(protocol.CodeNotFound, "the project %s has no stream %s", p.Slug, named)
	}
	if err != nil {
		return "", err
	}
	if own != "" && s.ID != own {
		return "", protocol.NewError(protocol.CodeForbidden, "a stream's coordinator launches only into its own stream, not into %s", s.Slug)
	}
	return named, nil
}

// inReach refuses a stream's coordinator a session of another stream, or of none (coordinators.md, "Who may call a
// tool"): the one check atc_stop, atc_relaunch, atc_command, atc_screen and atc_answer share, after their own. The
// launch is the session the rule reads: the session itself, or the managed lane an observed session descends from.
// The project's coordinator reaches every session its other rules allow.
func inReach(coordinator store.Session, p store.Project, launch store.Session, tool string) error {
	own := coordinator.CoordinatedStream(p)
	if own == "" || launch.StreamID != nil && *launch.StreamID == own {
		return nil
	}
	return protocol.NewError(protocol.CodeForbidden, "a stream's coordinator %s only the sessions of its own stream, and %s is not one of them", tool, launch.Handle)
}

// streamCap refuses a worker's launch into a stream whose max_workers its live managed workers reach, with
// limit_reached naming the stream (coordinators.md, "Limits"); stream is its ID or slug. It reads the stream and the count on q, so that a
// launch transaction reads them under its lock. A stream without a cap, and no stream, refuse nothing.
func streamCap(ctx context.Context, q *store.Queries, p store.Project, stream string) error {
	if stream == "" {
		return nil
	}
	s, err := q.FindStream(ctx, p.ID, stream)
	switch {
	case errors.Is(err, store.ErrNotFound):
		return nil // the launch refuses it as not_found
	case err != nil:
		return err
	case s.MaxWorkers == nil:
		return nil
	}
	workers, err := q.CountSessions(ctx, store.SessionFilter{ProjectID: p.ID, StreamID: s.ID, Role: store.RoleWorker, Kind: store.KindManaged, Live: true})
	if err != nil {
		return err
	}
	if workers >= *s.MaxWorkers {
		return protocol.NewError(protocol.CodeLimitReached, "%s: %d workers of the stream %s are live, its limit is %d; stop a finished one or wait",
			p.Slug, workers, s.Slug, *s.MaxWorkers)
	}
	return nil
}

// briefStreams are the project's streams as the coordinator's brief lists them.
func briefStreams(ctx context.Context, q *store.Queries, p store.Project) ([]briefStream, error) {
	streams, err := q.ListStreams(ctx, p.ID)
	if err != nil {
		return nil, err
	}
	out := make([]briefStream, 0, len(streams))
	for _, s := range streams {
		entry := briefStream{
			Slug: s.Slug, Name: s.Name, ScopeKind: s.ScopeKind, ScopeRef: deref(s.ScopeRef), Lead: s.Lead,
			Address: protocol.StreamCoordinatorAddress(p.Slug, s.Slug), Paths: s.Paths, MaxWorkers: s.MaxWorkers,
		}
		if s.NotesPath != nil && s.NotesRoot != nil {
			entry.Notes = *s.NotesPath + " in " + *s.NotesRoot
		}
		if entry.Paths == nil {
			entry.Paths = []string{}
		}
		out = append(out, entry)
	}
	return out, nil
}

// nameStreamScopes names each tracker project stream's Linear project from the Work view's cache, when it has read
// the project's items; a brief never waits on the tracker.
func (m *Module) nameStreamScopes(p store.Project, streams []briefStream) {
	if m.work == nil || p.TrackerKind != protocol.TrackerLinear || len(streams) == 0 {
		return
	}
	names := m.work.CachedLinearProjects(p.ID, deref(p.TrackerRef), p.TrackerConfig)
	for i := range streams {
		if streams[i].ScopeKind == protocol.StreamScopeTrackerProject {
			streams[i].ScopeName = names[streams[i].ScopeRef]
		}
	}
}
