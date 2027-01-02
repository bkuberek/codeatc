package store

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"github.com/bkuberek/codeatc/internal/protocol"
)

// Stream is one workstream of a project (data-model.md, "Workstreams"): a named part of its work, selected by a
// tracker project, a label or paths.
type Stream struct {
	ID         string   `db:"id"`
	ProjectID  string   `db:"project_id"`
	Slug       string   `db:"slug"`
	Name       string   `db:"name"`
	Position   int      `db:"position"`
	ScopeKind  string   `db:"scope_kind"`
	ScopeRef   *string  `db:"scope_ref"`
	Paths      []string `db:"paths"`
	NotesRoot  *string  `db:"notes_root"`
	NotesPath  *string  `db:"notes_path"`
	MaxWorkers *int     `db:"max_workers"`
	Lead       string   `db:"lead"`
	// CoordinatorLaneID and CoordinatorAdopted are a standing stream's coordinator: the console writes them (W3).
	CoordinatorLaneID  *string `db:"coordinator_lane_id"`
	CoordinatorAdopted bool    `db:"coordinator_adopted"`
	CreatedAt          int64   `db:"created_at"`
	UpdatedAt          int64   `db:"updated_at"`
}

// CoordinatedStream is the stream a coordinator session is scoped to (coordinators.md, "Streams"): its stream when
// it holds the role coordinator of the project p and is not the session p names as its coordinator, else "". A
// session with no stream, and the project's coordinator whatever stream it carries, coordinate the whole project.
func (s Session) CoordinatedStream(p Project) string {
	if s.Role != RoleCoordinator || s.StreamID == nil || s.ProjectID == nil || *s.ProjectID != p.ID ||
		p.CoordinatorLaneID != nil && *p.CoordinatorLaneID == s.LaneID {
		return ""
	}
	return *s.StreamID
}

const streamCols = `id, project_id, slug, name, position, scope_kind, scope_ref, paths, notes_root, notes_path, max_workers, lead,
  coordinator_lane_id, coordinator_adopted, created_at, updated_at`

// NewStream describes a stream to add. An empty Slug is made from the name; an empty ScopeKind is none; an empty
// Lead is none; a nil Position appends the stream after the project's others.
type NewStream struct {
	ID         string // generated when empty
	Slug       string
	Name       string
	ScopeKind  string
	ScopeRef   string
	Paths      []string
	NotesRoot  string
	NotesPath  string
	MaxWorkers *int
	Lead       string
	Position   *int
}

// StreamUpdate patches a stream. A nil field is left as it is; a field equal to the stored value is no change. The
// slug never changes. ScopeKind and ScopeRef change together; NotesRoot and NotesPath too, both "" for none.
// ClearMaxWorkers takes the cap away.
type StreamUpdate struct {
	Name            *string
	ScopeKind       *string
	ScopeRef        *string
	Paths           *[]string
	NotesRoot       *string
	NotesPath       *string
	MaxWorkers      *int
	ClearMaxWorkers bool
	Lead            *string
	Position        *int
}

// TrackerProject is a tracker project a snapshot's items name: what `create` makes a stream of.
type TrackerProject struct {
	ID   string
	Name string
}

// checkStreamShape refuses a stream that data-model.md, "Workstreams" does not take, against its project's tracker.
// It takes the lead none, standing (W3b; checkStandingLead checks the project's setting for a new standing lead) or
// on_demand (W4a).
func checkStreamShape(p Project, s Stream) error {
	name := s.Name
	switch {
	case name == "" || len(name) > protocol.MaxStreamName || strings.ContainsFunc(name, unicode.IsControl):
		return protocol.Invalid("a stream's name is 1 to %d bytes on one line", protocol.MaxStreamName)
	case s.Lead != protocol.StreamLeadNone && s.Lead != protocol.StreamLeadStanding && s.Lead != protocol.StreamLeadOnDemand:
		return protocol.Invalid("a stream's lead is none, standing or on_demand")
	case s.MaxWorkers != nil && *s.MaxWorkers < 0:
		return protocol.Invalid("a stream's max_workers is a whole number from 0, or empty for the project's cap alone")
	case len(s.Paths) > protocol.MaxStreamPaths:
		return protocol.Invalid("a stream owns at most %d paths", protocol.MaxStreamPaths)
	}
	ref := deref(s.ScopeRef)
	switch s.ScopeKind {
	case protocol.StreamScopeNone:
		if len(s.Paths) == 0 {
			return protocol.Invalid("a stream has a scope or paths, or both")
		}
	case protocol.StreamScopeTrackerProject:
		if p.TrackerKind != protocol.TrackerLinear {
			return protocol.Invalid("a stream's scope is a tracker project only while the project's tracker is linear")
		}
		if !protocol.ValidTrackerProjectID(ref) {
			return protocol.Invalid("a stream's tracker project is a Linear project UUID")
		}
	case protocol.StreamScopeLabel:
		if p.TrackerKind == protocol.TrackerNone {
			return protocol.Invalid("a stream's scope is a label only with a tracker")
		}
		if ref == "" || len(ref) > protocol.MaxStreamLabel || strings.ContainsFunc(ref, unicode.IsControl) {
			return protocol.Invalid("a stream's label is 1 to %d bytes on one line", protocol.MaxStreamLabel)
		}
	default:
		return protocol.Invalid("a stream's scope is none, tracker_project or label")
	}
	seen := map[string]bool{}
	for _, path := range s.Paths {
		if _, err := protocol.ValidateStreamPath(path); err != nil {
			return protocol.Invalid("%s", err)
		}
		if seen[path] {
			return protocol.Invalid("a stream names each path once")
		}
		seen[path] = true
	}
	if (s.NotesRoot == nil) != (s.NotesPath == nil) {
		return protocol.Invalid("a stream's notes name a root and a path together")
	}
	if s.NotesPath != nil {
		if err := protocol.ValidateStreamNotesPath(*s.NotesPath); err != nil {
			return protocol.Invalid("%s", err)
		}
	}
	return nil
}

// normalizeStream trims the owner's values and keeps a tracker project's ID in lowercase.
func normalizeStream(s *Stream) {
	s.Name = strings.TrimSpace(s.Name)
	if s.ScopeRef != nil {
		ref := strings.TrimSpace(*s.ScopeRef)
		if s.ScopeKind == protocol.StreamScopeTrackerProject {
			ref = strings.ToLower(ref)
		}
		s.ScopeRef = nullString(ref)
	}
	paths := make([]string, 0, len(s.Paths))
	for _, path := range s.Paths {
		if path = strings.TrimSpace(path); path != "" {
			paths = append(paths, path)
		}
	}
	s.Paths = paths
}

// checkStreamRefs refuses a notes root or a path's repository the project lacks, and a tracker project another
// stream of the project has. The caller holds the project's row.
func (q *Queries) checkStreamRefs(ctx context.Context, p Project, s Stream) error {
	if s.NotesRoot != nil {
		var n int
		if err := q.db.QueryRow(ctx, `SELECT (SELECT count(*) FROM repositories WHERE project_id = $1 AND slug = $2)
  + (SELECT count(*) FROM folders WHERE project_id = $1 AND slug = $2)`, p.ID, *s.NotesRoot).Scan(&n); err != nil {
			return fmt.Errorf("store: check stream notes root: %w", mapErr(err))
		}
		if n == 0 {
			return protocol.Invalid("the project %s has no repository or folder %s for the stream's notes", p.Slug, *s.NotesRoot)
		}
	}
	for _, path := range s.Paths {
		repo, _ := protocol.ValidateStreamPath(path)
		if repo == "" {
			continue
		}
		if _, err := q.FindRepository(ctx, p.ID, repo); errors.Is(err, ErrNotFound) {
			return protocol.Invalid("the project %s has no repository %s for the stream's path %s", p.Slug, repo, path)
		} else if err != nil {
			return err
		}
	}
	if s.ScopeKind == protocol.StreamScopeTrackerProject {
		var other string
		err := q.db.QueryRow(ctx, "SELECT slug FROM workstreams WHERE project_id = $1 AND scope_kind = 'tracker_project' AND scope_ref = $2 AND id <> $3",
			p.ID, deref(s.ScopeRef), s.ID).Scan(&other)
		switch {
		case err == nil:
			return protocol.Invalid("the stream %s has that tracker project already", other)
		case !errors.Is(mapErr(err), ErrNotFound):
			return fmt.Errorf("store: check stream scope: %w", mapErr(err))
		}
	}
	return nil
}

// streamSlugs reads the slugs of a project's streams.
func (q *Queries) streamSlugs(ctx context.Context, projectID string) (map[string]bool, error) {
	rows, err := queryAll[idRef](ctx, q.db, "SELECT slug AS id FROM workstreams WHERE project_id = $1", projectID)
	if err != nil {
		return nil, fmt.Errorf("store: stream slugs: %w", err)
	}
	out := make(map[string]bool, len(rows))
	for _, r := range rows {
		out[r.ID] = true
	}
	return out, nil
}

// freeStreamSlug is the slug made from a name, with -2, -3 and so on when it is taken or reserved; "" when the name
// gives none.
func freeStreamSlug(name string, taken map[string]bool) string {
	base := protocol.StreamSlugFrom(name)
	if base == "" {
		return ""
	}
	for n := 1; ; n++ {
		slug := base
		if n > 1 {
			suffix := "-" + strconv.Itoa(n)
			slug = strings.TrimRight(base[:min(len(base), 32-len(suffix))], "-") + suffix
		}
		if !taken[slug] && protocol.ValidStreamSlug(slug) {
			return slug
		}
	}
}

// insertStream writes a stream at the end of the project's order, or at position, moving the later ones down; the
// caller holds the project's row and has checked the stream.
func (q *Queries) insertStream(ctx context.Context, s Stream, position *int, count int) (Stream, error) {
	s.Position = count
	if position != nil && *position >= 0 && *position < count {
		s.Position = *position
		if _, err := q.db.Exec(ctx, "UPDATE workstreams SET position = position + 1 WHERE project_id = $1 AND position >= $2",
			s.ProjectID, s.Position); err != nil {
			return Stream{}, fmt.Errorf("store: make room for a stream: %w", mapErr(err))
		}
	}
	now := q.nowMs()
	out, err := queryOne[Stream](ctx, q.db, `
INSERT INTO workstreams (id, project_id, slug, name, position, scope_kind, scope_ref, paths, notes_root, notes_path, max_workers, lead, created_at, updated_at)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $13)
RETURNING `+streamCols, s.ID, s.ProjectID, s.Slug, s.Name, s.Position, s.ScopeKind, s.ScopeRef, nonNil(s.Paths), s.NotesRoot, s.NotesPath,
		s.MaxWorkers, s.Lead, now)
	if err != nil {
		return Stream{}, fmt.Errorf("store: create stream: %w", mapErr(err))
	}
	return out, nil
}

// unskip takes a tracker project off the project's stream_skip: a stream made for it by hand.
func (q *Queries) unskip(ctx context.Context, p Project, ref string) error {
	_, err := q.changeSkip(ctx, p, "", ref)
	return err
}

// changeSkip adds a tracker project to the project's stream_skip and takes another off it, in one write; "" is none.
// It answers whether add joined the list. A list that holds protocol.MaxStreamSkip already, without add, is
// stream_skip_full: the owner clears it first.
func (q *Queries) changeSkip(ctx context.Context, p Project, add, remove string) (bool, error) {
	skip := slices.DeleteFunc(nonNil(slices.Clone(p.StreamSkip)), func(id string) bool { return remove != "" && id == remove })
	added := add != "" && add != remove && !slices.Contains(skip, add)
	if added {
		if len(skip) >= protocol.MaxStreamSkip {
			return false, protocol.NewError(protocol.CodeStreamSkipFull,
				"the project %s skips %d Linear projects, the most it may: clear the list in Settings first", p.Slug, protocol.MaxStreamSkip)
		}
		skip = append(skip, add)
	}
	if len(skip) == len(p.StreamSkip) && !added {
		return false, nil
	}
	if _, err := q.db.Exec(ctx, "UPDATE projects SET stream_skip = $2 WHERE id = $1", p.ID, skip); err != nil {
		return false, fmt.Errorf("store: stream skip: %w", mapErr(err))
	}
	return added, nil
}

// SkipTrackerProject adds a tracker project to the project's stream_skip, the Work page's Dismiss of a proposal, and
// writes project.updated with the list. A project already in the list writes nothing; a full list is
// stream_skip_full; a tracker project a stream claims is invalid.
func (q *Queries) SkipTrackerProject(ctx context.Context, projectID, trackerProjectID, by string) (Project, error) {
	id := strings.ToLower(strings.TrimSpace(trackerProjectID))
	if !protocol.ValidTrackerProjectID(id) {
		return Project{}, protocol.Invalid("a tracker project ID is a Linear project UUID")
	}
	var out Project
	err := q.atomic(ctx, func(ctx context.Context, q *Queries) error {
		p, err := q.lockProject(ctx, projectID)
		if err != nil {
			return err
		}
		out = p
		if slices.Contains(p.StreamSkip, id) {
			return nil
		}
		claimed, err := queryAll[idRef](ctx, q.db,
			"SELECT id FROM workstreams WHERE project_id = $1 AND scope_kind = $2 AND scope_ref = $3", p.ID, protocol.StreamScopeTrackerProject, id)
		if err != nil {
			return fmt.Errorf("store: list streams: %w", err)
		}
		if len(claimed) > 0 {
			return protocol.Invalid("a stream of the project %s has the Linear project %s: remove the stream instead", p.Slug, id)
		}
		if _, err := q.changeSkip(ctx, p, id, ""); err != nil {
			return err
		}
		if err := q.touchProject(ctx, p.ID); err != nil {
			return err
		}
		if out, err = q.lockProject(ctx, p.ID); err != nil {
			return err
		}
		return q.emit(ctx, OwnerActor(by), protocol.EventProjectUpdated, Subject{SubjectProject, p.ID}, map[string]any{"stream_skip": nonNil(out.StreamSkip)})
	})
	return out, err
}

// streamData is what a stream's event records of it: never the notes file's contents, which the console never reads.
func streamData(s Stream) map[string]any {
	return map[string]any{
		"stream_id": s.ID, "slug": s.Slug, "name": s.Name, "position": s.Position, "scope_kind": s.ScopeKind, "scope_ref": s.ScopeRef,
		"paths": nonNil(s.Paths), "notes_root": s.NotesRoot, "notes_path": s.NotesPath, "max_workers": s.MaxWorkers, "lead": s.Lead,
	}
}

// CreateStream adds a stream to a project and writes stream.created. A project has at most protocol.MaxStreams
// streams. A tracker project stream takes its tracker project off the project's stream_skip.
func (q *Queries) CreateStream(ctx context.Context, projectID string, n NewStream, by Actor) (Stream, error) {
	s := Stream{
		ID: n.ID, ProjectID: projectID, Slug: n.Slug, Name: n.Name, ScopeKind: n.ScopeKind, ScopeRef: nullString(n.ScopeRef),
		Paths: nonNil(n.Paths), NotesRoot: nullString(strings.TrimSpace(n.NotesRoot)), NotesPath: nullString(strings.TrimSpace(n.NotesPath)),
		MaxWorkers: n.MaxWorkers, Lead: n.Lead,
	}
	if s.ScopeKind == "" {
		s.ScopeKind = protocol.StreamScopeNone
	}
	if s.Lead == "" {
		s.Lead = protocol.StreamLeadNone
	}
	normalizeStream(&s)
	if s.Slug != "" && !protocol.ValidStreamSlug(s.Slug) {
		return Stream{}, protocol.Invalid("a stream's slug is a lowercase letter, then letters, digits and hyphens, up to 32 characters, and not one of %s",
			strings.Join(protocol.ReservedRoleSlugs, ", "))
	}
	var out Stream
	err := q.atomic(ctx, func(ctx context.Context, q *Queries) error {
		p, err := q.lockProject(ctx, projectID)
		if err != nil {
			return err
		}
		if err := checkStreamShape(p, s); err != nil {
			return err
		}
		if err := q.checkStreamCapCeiling(ctx, s.MaxWorkers); err != nil {
			return err
		}
		if err := checkStandingLead(p, s.Lead); err != nil {
			return err
		}
		taken, err := q.streamSlugs(ctx, projectID)
		if err != nil {
			return err
		}
		switch {
		case len(taken) >= protocol.MaxStreams:
			return protocol.Invalid("the project %s has %d streams, the most it may have", p.Slug, protocol.MaxStreams)
		case s.Slug != "" && taken[s.Slug]:
			return protocol.Invalid("the project %s has a stream with the slug %s", p.Slug, s.Slug)
		case s.Slug == "":
			if s.Slug = freeStreamSlug(s.Name, taken); s.Slug == "" {
				return protocol.Invalid("a stream's name needs a letter or a digit to make its slug from, or give a slug")
			}
		}
		if s.ID == "" {
			s.ID = q.newID()
		}
		if err := q.checkStreamRefs(ctx, p, s); err != nil {
			return err
		}
		if out, err = q.insertStream(ctx, s, n.Position, len(taken)); err != nil {
			return err
		}
		if out.ScopeKind == protocol.StreamScopeTrackerProject {
			if err := q.unskip(ctx, p, deref(out.ScopeRef)); err != nil {
				return err
			}
		}
		if err := q.touchProject(ctx, projectID); err != nil {
			return err
		}
		return q.emit(ctx, by, protocol.EventStreamCreated, Subject{SubjectProject, projectID}, streamData(out))
	})
	return out, err
}

// checkStreamCapCeiling refuses a stream's new cap above the project_worker_cap_max setting, as a project's is
// (data-model.md, "Workstreams"); the setting is read in the write's own transaction. nil, the project's cap alone,
// always fits.
func (q *Queries) checkStreamCapCeiling(ctx context.Context, n *int) error {
	if n == nil {
		return nil
	}
	ceiling, err := q.projectWorkerCapMaxNow(ctx)
	if err != nil {
		return err
	}
	return checkWorkerCapCeiling(ceiling, "a stream's max_workers", *n)
}

// CreateTrackerStreams makes a stream of each tracker project, in one transaction, as streams_from_tracker create
// does (work.md, "Streams from the tracker"): scope tracker_project, the project's name, a slug made from it, the
// next position, lead none, no paths, notes or cap, written by the console. A tracker project a stream has already,
// one in stream_skip, and one past the limit of streams are left out. It answers the streams it made.
func (q *Queries) CreateTrackerStreams(ctx context.Context, projectID string, projects []TrackerProject) ([]Stream, error) {
	var made []Stream
	err := q.atomic(ctx, func(ctx context.Context, q *Queries) error {
		made = nil
		p, err := q.lockProject(ctx, projectID)
		if err != nil {
			return err
		}
		if p.StreamsFromTracker != protocol.StreamsCreate || p.TrackerKind != protocol.TrackerLinear || p.ArchivedAt != nil {
			return nil
		}
		existing, err := queryAll[Stream](ctx, q.db, "SELECT "+streamCols+" FROM workstreams WHERE project_id = $1", projectID)
		if err != nil {
			return fmt.Errorf("store: list streams: %w", err)
		}
		taken, claimed := map[string]bool{}, map[string]bool{}
		for _, s := range existing {
			taken[s.Slug] = true
			if s.ScopeKind == protocol.StreamScopeTrackerProject {
				claimed[deref(s.ScopeRef)] = true
			}
		}
		count := len(existing)
		for _, tp := range projects {
			id := strings.ToLower(tp.ID)
			name := strings.TrimSpace(tp.Name)
			if name == "" {
				name = id
			}
			if !protocol.ValidTrackerProjectID(id) || claimed[id] || slices.Contains(p.StreamSkip, id) || count >= protocol.MaxStreams {
				continue
			}
			s := Stream{ID: q.newID(), ProjectID: projectID, Name: name, ScopeKind: protocol.StreamScopeTrackerProject, ScopeRef: &id,
				Paths: []string{}, Lead: protocol.StreamLeadNone, Slug: freeStreamSlug(name, taken)}
			if s.Slug == "" {
				s.Slug = freeStreamSlug("s-"+id[:8], taken)
			}
			if checkStreamShape(p, s) != nil {
				continue
			}
			out, err := q.insertStream(ctx, s, nil, count)
			if err != nil {
				return err
			}
			if err := q.emit(ctx, SystemActor, protocol.EventStreamCreated, Subject{SubjectProject, projectID}, streamData(out)); err != nil {
				return err
			}
			taken[out.Slug], claimed[id] = true, true
			count++
			made = append(made, out)
		}
		if len(made) > 0 {
			return q.touchProject(ctx, projectID)
		}
		return nil
	})
	return made, err
}

// LockStream reads a stream FOR UPDATE in the caller's transaction: a change of its coordinator waits until the
// transaction ends. Take it before the stream's project.
func (q *Queries) LockStream(ctx context.Context, id string) (Stream, error) {
	return q.lockStream(ctx, id)
}

// lockStream reads a stream FOR UPDATE.
func (q *Queries) lockStream(ctx context.Context, id string) (Stream, error) {
	s, err := queryOne[Stream](ctx, q.db, "SELECT "+streamCols+" FROM workstreams WHERE id = $1 FOR UPDATE", id)
	if err != nil {
		return s, fmt.Errorf("store: lock stream: %w", err)
	}
	return s, nil
}

// liveStreamSession is the stream's live coordinator, else its oldest live session, if any: what makes deleting a
// stream, or changing its lead, stream_in_use.
func (q *Queries) liveStreamSession(ctx context.Context, s Stream) (Session, bool, error) {
	out, err := queryOne[Session](ctx, q.db, "SELECT "+sessionCols+` FROM sessions
		WHERE (lane_id = $1 OR stream_id = $2) AND state <> 'ended' ORDER BY lane_id = $1 DESC, created_at, lane_id LIMIT 1`,
		deref(s.CoordinatorLaneID), s.ID)
	if errors.Is(err, ErrNotFound) {
		return Session{}, false, nil
	}
	return out, err == nil, err
}

// checkStandingLead refuses a stream's new lead standing while the project's standing_leads_allowed is off
// (coordinators.md, "Streams").
func checkStandingLead(p Project, lead string) error {
	if lead == protocol.StreamLeadStanding && !p.StandingLeadsAllowed {
		return protocol.Invalid("the project %s has standing_leads_allowed off: a stream's lead cannot be standing", p.Slug)
	}
	return nil
}

// checkNoStreamCoordinator refuses a change while the stream names a coordinator, live or ended, with stream_in_use:
// the owner releases it first, so an ended stream coordinator never loses its stream (coordinators.md, "Streams").
func (q *Queries) checkNoStreamCoordinator(ctx context.Context, s Stream, doing string) error {
	if s.CoordinatorLaneID == nil {
		return nil
	}
	name := "lane:" + *s.CoordinatorLaneID
	if c, err := q.GetSession(ctx, *s.CoordinatorLaneID); err == nil {
		name = c.Handle
	} else if !errors.Is(err, ErrNotFound) {
		return err
	}
	return protocol.NewError(protocol.CodeStreamInUse, "the stream %s names a coordinator, %s: release it before %s", s.Slug, name, doing)
}

// SetStreamCoordinator names a standing stream's coordinator session and whether the owner adopted it, and writes
// stream.updated with both; an empty lane clears them. Naming what the stream names already writes nothing. The
// requests that waited on the coordinator it named go to the owner (coordinator_changed).
func (q *Queries) SetStreamCoordinator(ctx context.Context, streamID, laneID string, adopted bool, by Actor) error {
	adopted = adopted && laneID != ""
	return q.atomic(ctx, func(ctx context.Context, q *Queries) error {
		cur, err := q.lockStream(ctx, streamID)
		if err != nil {
			return err
		}
		if deref(cur.CoordinatorLaneID) == laneID && cur.CoordinatorAdopted == adopted {
			return nil
		}
		if _, err := q.db.Exec(ctx, "UPDATE workstreams SET coordinator_lane_id = $2, coordinator_adopted = $3, updated_at = $4 WHERE id = $1",
			streamID, nullString(laneID), adopted, q.nowMs()); err != nil {
			return fmt.Errorf("store: set stream coordinator: %w", mapErr(err))
		}
		if old := deref(cur.CoordinatorLaneID); old != "" && old != laneID {
			if err := q.escalateCoordinatorRequests(ctx, protocol.EscalatedCoordinatorGone, "coordinator_lane_id = $3::text", old); err != nil {
				return err
			}
		}
		if err := q.touchProject(ctx, cur.ProjectID); err != nil {
			return err
		}
		return q.emit(ctx, by, protocol.EventStreamUpdated, Subject{SubjectProject, cur.ProjectID}, map[string]any{
			"stream_id": streamID, "slug": cur.Slug, "fields": []string{"coordinator_lane_id", "coordinator_adopted"},
			"coordinator_lane_id": nullString(laneID), "coordinator_adopted": adopted,
		})
	})
}

// ListCoordinatedStreams reads the streams of every project that name a coordinator, in one query: what the
// supervisor looks after beside the projects' coordinators and standing roles.
func (q *Queries) ListCoordinatedStreams(ctx context.Context) ([]Stream, error) {
	return queryAll[Stream](ctx, q.db,
		"SELECT "+streamCols+" FROM workstreams WHERE coordinator_lane_id IS NOT NULL ORDER BY project_id, position, slug")
}

// GetStream returns one stream by its ID.
func (q *Queries) GetStream(ctx context.Context, id string) (Stream, error) {
	return queryOne[Stream](ctx, q.db, "SELECT "+streamCols+" FROM workstreams WHERE id = $1", id)
}

// UpdateStream applies the fields that differ from the stored ones and writes stream.updated with their names. A
// patch that changes nothing writes nothing. A lead change while the stream names a coordinator is stream_in_use. A
// scope moved off a tracker project adds it to stream_skip, as a delete does (stream_skip_full when the list is full),
// and a scope moved onto one takes it off.
func (q *Queries) UpdateStream(ctx context.Context, id string, u StreamUpdate, by string) (Stream, error) {
	if (u.ScopeKind == nil) != (u.ScopeRef == nil) {
		return Stream{}, protocol.Invalid("a stream's scope changes as its kind and its ref together")
	}
	if (u.NotesRoot == nil) != (u.NotesPath == nil) {
		return Stream{}, protocol.Invalid("a stream's notes change as their root and path together")
	}
	var out Stream
	err := q.atomic(ctx, func(ctx context.Context, q *Queries) error {
		cur, err := q.lockStream(ctx, id)
		if err != nil {
			return err
		}
		p, err := q.lockProject(ctx, cur.ProjectID)
		if err != nil {
			return err
		}
		out = cur
		next := cur
		if u.Name != nil {
			next.Name = *u.Name
		}
		if u.ScopeKind != nil {
			next.ScopeKind, next.ScopeRef = *u.ScopeKind, nullString(*u.ScopeRef)
		}
		if u.Paths != nil {
			next.Paths = nonNil(*u.Paths)
		}
		if u.NotesRoot != nil {
			next.NotesRoot, next.NotesPath = nullString(strings.TrimSpace(*u.NotesRoot)), nullString(strings.TrimSpace(*u.NotesPath))
		}
		switch {
		case u.ClearMaxWorkers:
			next.MaxWorkers = nil
		case u.MaxWorkers != nil:
			next.MaxWorkers = u.MaxWorkers
		}
		if u.Lead != nil {
			next.Lead = *u.Lead
		}
		normalizeStream(&next)
		var cols, fields []string
		args := []any{id}
		data := map[string]any{"stream_id": id, "slug": cur.Slug}
		set := func(col string, changed bool, value any) {
			if !changed {
				return
			}
			args = append(args, value)
			cols = append(cols, col+" = $"+strconv.Itoa(len(args)))
			fields = append(fields, col)
			data[col] = value
		}
		set("name", next.Name != cur.Name, next.Name)
		set("scope_kind", next.ScopeKind != cur.ScopeKind, next.ScopeKind)
		set("scope_ref", deref(next.ScopeRef) != deref(cur.ScopeRef), next.ScopeRef)
		set("paths", !slices.Equal(next.Paths, nonNil(cur.Paths)), next.Paths)
		set("notes_root", deref(next.NotesRoot) != deref(cur.NotesRoot), next.NotesRoot)
		set("notes_path", deref(next.NotesPath) != deref(cur.NotesPath), next.NotesPath)
		set("max_workers", !equalIntPtr(next.MaxWorkers, cur.MaxWorkers), next.MaxWorkers)
		set("lead", next.Lead != cur.Lead, next.Lead)
		moved := u.Position != nil && *u.Position != cur.Position
		if len(cols) == 0 && !moved {
			return nil
		}
		if len(cols) > 0 {
			if err := checkStreamShape(p, next); err != nil {
				return err
			}
			// Only a new cap must fit the ceiling: one the stream holds above a lowered setting stays.
			if !equalIntPtr(next.MaxWorkers, cur.MaxWorkers) {
				if err := q.checkStreamCapCeiling(ctx, next.MaxWorkers); err != nil {
					return err
				}
			}
			if err := q.checkStreamRefs(ctx, p, next); err != nil {
				return err
			}
			if next.Lead != cur.Lead {
				if err := q.checkNoStreamCoordinator(ctx, cur, "changing its lead"); err != nil {
					return err
				}
				if err := checkStandingLead(p, next.Lead); err != nil {
					return err
				}
			}
		}
		if moved {
			if err := q.moveStream(ctx, cur, *u.Position); err != nil {
				return err
			}
			fields = append(fields, "position")
		}
		args = append(args, q.nowMs())
		cols = append(cols, "updated_at = $"+strconv.Itoa(len(args)))
		out, err = queryOne[Stream](ctx, q.db, "UPDATE workstreams SET "+strings.Join(cols, ", ")+" WHERE id = $1 RETURNING "+streamCols, args...)
		if err != nil {
			return fmt.Errorf("store: update stream: %w", mapErr(err))
		}
		data["position"] = out.Position
		data["fields"] = fields
		// A scope moved off a tracker project skips it, as a delete does, so create does not make it again; a scope moved
		// onto one takes it off the list.
		if scopeMoved := next.ScopeKind != cur.ScopeKind || deref(next.ScopeRef) != deref(cur.ScopeRef); scopeMoved {
			var add, remove string
			if cur.ScopeKind == protocol.StreamScopeTrackerProject {
				add = deref(cur.ScopeRef)
			}
			if next.ScopeKind == protocol.StreamScopeTrackerProject {
				remove = deref(next.ScopeRef)
			}
			added, err := q.changeSkip(ctx, p, add, remove)
			if err != nil {
				return err
			}
			if added {
				data["skipped"] = add
			}
		}
		if err := q.touchProject(ctx, cur.ProjectID); err != nil {
			return err
		}
		return q.emit(ctx, OwnerActor(by), protocol.EventStreamUpdated, Subject{SubjectProject, cur.ProjectID}, data)
	})
	return out, err
}

// moveStream puts a stream at a position of its project's order, clamped to the order, and renumbers the others so
// the positions run from 0 without gaps.
func (q *Queries) moveStream(ctx context.Context, s Stream, position int) error {
	rows, err := queryAll[idRef](ctx, q.db, "SELECT id FROM workstreams WHERE project_id = $1 AND id <> $2 ORDER BY position, slug", s.ProjectID, s.ID)
	if err != nil {
		return fmt.Errorf("store: order streams: %w", err)
	}
	ids := make([]string, 0, len(rows)+1)
	for _, r := range rows {
		ids = append(ids, r.ID)
	}
	position = max(0, min(position, len(ids)))
	ids = slices.Insert(ids, position, s.ID)
	for i, id := range ids {
		if _, err := q.db.Exec(ctx, "UPDATE workstreams SET position = $2 WHERE id = $1 AND position <> $2", id, i); err != nil {
			return fmt.Errorf("store: order streams: %w", mapErr(err))
		}
	}
	return nil
}

// DeleteStream removes a stream and writes stream.deleted. A stream with a live session (its coordinator, or a session
// whose stream_id names it) is stream_in_use; ended sessions keep their history through ON DELETE SET NULL. A tracker
// project stream's tracker project joins the project's stream_skip, so `create` does not make it again and the Work
// page does not propose it; a full list is stream_skip_full.
func (q *Queries) DeleteStream(ctx context.Context, id, by string) error {
	return q.atomic(ctx, func(ctx context.Context, q *Queries) error {
		s, err := q.lockStream(ctx, id)
		if err != nil {
			return err
		}
		p, err := q.lockProject(ctx, s.ProjectID)
		if err != nil {
			return err
		}
		if live, ok, err := q.liveStreamSession(ctx, s); err != nil {
			return err
		} else if ok {
			return protocol.NewError(protocol.CodeStreamInUse, "the stream %s has a live session, %s: stop or release it first", s.Slug, live.Handle)
		}
		if err := q.checkNoStreamCoordinator(ctx, s, "removing it"); err != nil {
			return err
		}
		if _, err := q.db.Exec(ctx, "DELETE FROM workstreams WHERE id = $1", id); err != nil {
			return fmt.Errorf("store: delete stream: %w", mapErr(err))
		}
		if _, err := q.db.Exec(ctx, "UPDATE workstreams SET position = position - 1 WHERE project_id = $1 AND position > $2", s.ProjectID, s.Position); err != nil {
			return fmt.Errorf("store: order streams: %w", mapErr(err))
		}
		data := map[string]any{"stream_id": id, "slug": s.Slug}
		if s.ScopeKind == protocol.StreamScopeTrackerProject {
			ref := deref(s.ScopeRef)
			added, err := q.changeSkip(ctx, p, ref, "")
			if err != nil {
				return err
			}
			if added {
				data["skipped"] = ref
			}
		}
		if err := q.touchProject(ctx, s.ProjectID); err != nil {
			return err
		}
		return q.emit(ctx, OwnerActor(by), protocol.EventStreamDeleted, Subject{SubjectProject, s.ProjectID}, data)
	})
}

// FindStream returns a project's stream by its ID or its slug.
func (q *Queries) FindStream(ctx context.Context, projectID, idOrSlug string) (Stream, error) {
	return queryOne[Stream](ctx, q.db,
		"SELECT "+streamCols+" FROM workstreams WHERE project_id = $1 AND (id = $2 OR slug = $2)", projectID, idOrSlug)
}

// ListStreams returns the streams of the projects, by project and position, in one query.
func (q *Queries) ListStreams(ctx context.Context, projectIDs ...string) ([]Stream, error) {
	if projectIDs == nil {
		projectIDs = []string{}
	}
	return queryAll[Stream](ctx, q.db,
		"SELECT "+streamCols+" FROM workstreams WHERE project_id = ANY($1) ORDER BY project_id, position, slug", projectIDs)
}

func equalIntPtr(a, b *int) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
}

// touchProject moves the project's updated_at, so that a view of the project (the Work view) sees its streams changed.
func (q *Queries) touchProject(ctx context.Context, projectID string) error {
	if _, err := q.db.Exec(ctx, "UPDATE projects SET updated_at = $2 WHERE id = $1", projectID, q.nowMs()); err != nil {
		return fmt.Errorf("store: touch project: %w", mapErr(err))
	}
	return nil
}

// checkSessionStream refuses a launch into a stream that is not one of the launch's project's, checked in the launch's
// transaction so that a stream deleted since the request was read is not_found. An empty stream is none.
func (q *Queries) checkSessionStream(ctx context.Context, streamID, projectID string) error {
	if streamID == "" {
		return nil
	}
	// The row lock orders the launch with a delete of the stream: a delete that locked first leaves no row, and one
	// that comes after sees this launch's live session and is stream_in_use.
	_, err := queryOne[Stream](ctx, q.db, "SELECT "+streamCols+" FROM workstreams WHERE id = $1 AND project_id = $2 FOR UPDATE", streamID, projectID)
	if errors.Is(err, ErrNotFound) {
		return protocol.NewError(protocol.CodeNotFound, "the project has no such stream")
	}
	return err
}

// StreamsByID reads the streams of the given IDs, for the views that name a session's stream. Unknown IDs are left
// out.
func (q *Queries) StreamsByID(ctx context.Context, ids []string) (map[string]Stream, error) {
	out := make(map[string]Stream, len(ids))
	if len(ids) == 0 {
		return out, nil
	}
	rows, err := queryAll[Stream](ctx, q.db, `SELECT `+streamCols+` FROM workstreams WHERE id = ANY($1)`, ids)
	if err != nil {
		return nil, err
	}
	for _, s := range rows {
		normalizeStream(&s)
		out[s.ID] = s
	}
	return out, nil
}
