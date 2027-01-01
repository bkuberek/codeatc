package coordinators

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"

	"github.com/bkuberek/codeatc/internal/console"
	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/store"
)

// The owner's routes of a project's workstreams (work.md, "Owner routes"). {stream} is a stream's ID or its slug
// within the project. Starting, adopting and releasing a stream's coordinator come with W3.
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
	CreatedAt          int64            `json:"created_at"`
	UpdatedAt          int64            `json:"updated_at"`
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

// streamView renders one stream.
func streamView(s store.Stream) StreamView {
	v := StreamView{
		ID: s.ID, ProjectID: s.ProjectID, Slug: s.Slug, Name: s.Name, Position: s.Position,
		Scope: StreamScopeView{Kind: s.ScopeKind, Ref: deref(s.ScopeRef)}, Paths: nonNilStrings(s.Paths), MaxWorkers: s.MaxWorkers,
		Lead: s.Lead, CoordinatorLaneID: s.CoordinatorLaneID, CoordinatorAdopted: s.CoordinatorAdopted, CreatedAt: s.CreatedAt, UpdatedAt: s.UpdatedAt,
	}
	if s.NotesRoot != nil && s.NotesPath != nil {
		v.Notes = &StreamNotesView{Root: *s.NotesRoot, Path: *s.NotesPath}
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
	for _, s := range streams {
		out[s.ProjectID] = append(out[s.ProjectID], streamView(s))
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
	protocol.WriteJSON(w, status, map[string]any{"stream": streamView(s)})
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
