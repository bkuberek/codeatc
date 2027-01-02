package requests

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"strconv"
	"strings"

	"github.com/bkuberek/codeatc/internal/console"
	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/store"
)

// The page sizes of GET /v1/requests.
const (
	defaultPage = 100
	maxPage     = 1000
)

// Party is a session as a request names it: the asker or the coordinator.
type Party struct {
	LaneID   string `json:"lane_id"`
	Handle   string `json:"handle,omitempty"`
	Address  string `json:"address"`
	Name     string `json:"name,omitempty"`
	Role     string `json:"role,omitempty"`
	Provider string `json:"provider,omitempty"`
	Machine  string `json:"machine,omitempty"`
	Ended    bool   `json:"ended,omitempty"`
}

// AnswerView is a request's answer. By is "owner" or the coordinator.
type AnswerView struct {
	Option  string `json:"option"`
	Index   int    `json:"index"`
	Comment string `json:"comment,omitempty"`
	By      any    `json:"by"`
	At      int64  `json:"at"`
}

// EscalationView is a request's escalation. By is "system" or the coordinator.
type EscalationView struct {
	By         any    `json:"by"`
	Reason     string `json:"reason"`
	ReasonText string `json:"reason_text,omitempty"`
	Note       string `json:"note,omitempty"`
	At         int64  `json:"at"`
}

// FileView is a file of a request, with the routes that serve it.
type FileView struct {
	protocol.Attachment
	URL         string `json:"url"`
	ArtifactURL string `json:"artifact_url,omitempty"`
}

// View is a request as the owner's browser reads it (owner-requests.md, "Routes"). Times are epoch milliseconds.
type View struct {
	ID       string   `json:"id"`
	ThreadID string   `json:"thread_id"`
	Kind     string   `json:"kind"`
	State    string   `json:"state"`
	Question string   `json:"question"`
	Options  []string `json:"options"`
	Detail   string   `json:"detail,omitempty"`
	// Item is the tracker item the request is about (work.md, "Owner requests on an item").
	Item         string          `json:"item,omitempty"`
	Asker        Party           `json:"asker"`
	Coordinator  *Party          `json:"coordinator,omitempty"`
	Project      string          `json:"project,omitempty"`
	ProjectID    string          `json:"project_id,omitempty"`
	CreatedAt    int64           `json:"created_at"`
	ExpiresAt    int64           `json:"expires_at"`
	ClosedAt     *int64          `json:"closed_at,omitempty"`
	UpdatedAt    int64           `json:"updated_at"`
	Answer       *AnswerView     `json:"answer,omitempty"`
	Escalation   *EscalationView `json:"escalation,omitempty"`
	CancelReason string          `json:"cancel_reason,omitempty"`
	Attachments  []FileView      `json:"attachments,omitempty"`
}

// getRequests lists requests, oldest first, with the counts the Approvals badge reads.
func (m *Module) getRequests(w http.ResponseWriter, r *http.Request, _ console.Owner) error {
	ctx := r.Context()
	f, err := m.filter(ctx, r)
	if err != nil {
		return err
	}
	rows, err := m.st.ListRequests(ctx, f)
	if err != nil {
		return err
	}
	views, err := m.views(ctx, rows)
	if err != nil {
		return err
	}
	atOwner, atCoordinator, err := m.st.RequestTotals(ctx)
	if err != nil {
		return err
	}
	answer := map[string]any{"requests": views, "at_owner": atOwner, "at_coordinator": atCoordinator}
	if len(rows) == f.Limit {
		last := rows[len(rows)-1]
		answer["next"] = strconv.FormatInt(last.CreatedAt, 10) + "." + last.ID
	}
	protocol.WriteJSON(w, http.StatusOK, answer)
	return nil
}

// filter reads the query of GET /v1/requests.
func (m *Module) filter(ctx context.Context, r *http.Request) (store.RequestFilter, error) {
	q := r.URL.Query()
	if err := protocol.CheckRequestItem(q.Get("item")); err != nil {
		return store.RequestFilter{}, err
	}
	f := store.RequestFilter{Item: q.Get("item"), Limit: defaultPage, Kind: q.Get("kind")}
	switch state := q.Get("state"); {
	case state == "" || state == "open":
	case state == "closed":
		f.ClosedOnly = true
	case state == "all":
		f.States = []string{store.RequestAtCoordinator, store.RequestAtOwner, store.RequestAnswered, store.RequestExpired, store.RequestCanceled}
	case slices.Contains([]string{store.RequestAtCoordinator, store.RequestAtOwner, store.RequestAnswered, store.RequestExpired, store.RequestCanceled}, state):
		f.States = []string{state}
	default:
		return f, protocol.Invalid("state is open, closed, all, at_coordinator, at_owner, answered, expired or canceled")
	}
	if f.Kind != "" && !slices.Contains(protocol.RequestKinds, f.Kind) {
		return f, protocol.Invalid("kind is decision, approval or check")
	}
	if raw := q.Get("limit"); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 1 || n > maxPage {
			return f, protocol.Invalid("limit is 1 to %d", maxPage)
		}
		f.Limit = n
	}
	if raw := q.Get("closed_since"); raw != "" {
		n, err := strconv.ParseInt(raw, 10, 64)
		if err != nil || n < 1 {
			return f, protocol.Invalid("closed_since is a time in epoch milliseconds")
		}
		f.ClosedSince = n
	}
	if raw := q.Get("cursor"); raw != "" {
		at, id, ok := strings.Cut(raw, ".")
		n, err := strconv.ParseInt(at, 10, 64)
		if !ok || err != nil || !protocol.ValidULID(id) {
			return f, protocol.Invalid("cursor is the next of an earlier answer")
		}
		f.AfterCreated, f.AfterID = n, id
	}
	if slug := q.Get("project"); slug != "" {
		p, err := m.st.GetProjectBySlug(ctx, slug)
		if errors.Is(err, store.ErrNotFound) && protocol.ValidULID(slug) {
			p, err = m.st.GetProject(ctx, slug)
		}
		if errors.Is(err, store.ErrNotFound) {
			return f, protocol.NewError(protocol.CodeNotFound, "there is no project %q", slug)
		}
		if err != nil {
			return f, err
		}
		f.ProjectID = p.ID
	}
	if lane := q.Get("lane"); lane != "" {
		s, err := m.sessionNamed(ctx, lane)
		if err != nil {
			return f, err
		}
		f.AskerLaneID = s.LaneID
	}
	return f, nil
}

// sessionNamed finds a session by its lane ID or its handle.
func (m *Module) sessionNamed(ctx context.Context, name string) (store.Session, error) {
	var s store.Session
	var err error
	if protocol.ValidULID(name) {
		s, err = m.st.GetSession(ctx, name)
	} else {
		s, err = m.st.GetSessionByHandle(ctx, strings.TrimPrefix(name, protocol.AddressHandle))
	}
	if errors.Is(err, store.ErrNotFound) {
		return s, protocol.NewError(protocol.CodeNotFound, "there is no session %q", name)
	}
	return s, err
}

// getRequest answers one request.
func (m *Module) getRequest(w http.ResponseWriter, r *http.Request, _ console.Owner) error {
	request, err := m.loadRequest(r.Context(), r.PathValue("id"))
	if err != nil {
		return err
	}
	views, err := m.views(r.Context(), []store.Request{request})
	if err != nil {
		return err
	}
	protocol.WriteJSON(w, http.StatusOK, map[string]any{"request": views[0]})
	return nil
}

// views builds the views of requests: the askers and coordinators by key, the projects and the files in one read
// each.
func (m *Module) views(ctx context.Context, rows []store.Request) ([]View, error) {
	out := make([]View, 0, len(rows))
	if len(rows) == 0 {
		return out, nil
	}
	ids := make([]string, len(rows))
	for i, r := range rows {
		ids[i] = r.ID
	}
	files, err := m.st.RequestFiles(ctx, ids)
	if err != nil {
		return nil, err
	}
	p := &parties{m: m, ctx: ctx, sessions: map[string]*store.Session{}, machines: map[string]string{}, projects: map[string]string{}}
	for _, r := range rows {
		v := View{
			ID: r.ID, ThreadID: r.ID, Kind: r.Kind, State: r.State, Question: r.Question, Options: r.Options,
			CreatedAt: r.CreatedAt, ExpiresAt: r.ExpiresAt, ClosedAt: r.ClosedAt, UpdatedAt: r.UpdatedAt,
		}
		if r.Detail != nil {
			v.Detail = *r.Detail
		}
		if r.Item != nil {
			v.Item = *r.Item
		}
		if v.Asker, err = p.party(r.AskerLaneID); err != nil {
			return nil, err
		}
		if r.CoordinatorLaneID != nil {
			c, err := p.party(*r.CoordinatorLaneID)
			if err != nil {
				return nil, err
			}
			v.Coordinator = &c
		}
		if r.ProjectID != nil {
			v.ProjectID = *r.ProjectID
			if v.Project, err = p.project(*r.ProjectID); err != nil {
				return nil, err
			}
		}
		if r.State == store.RequestAnswered && r.AnswerIndex != nil {
			a := &AnswerView{Option: r.Answer(), Index: *r.AnswerIndex, By: store.RequestAnsweredByOwner}
			if r.ClosedAt != nil {
				a.At = *r.ClosedAt
			}
			if r.AnswerComment != nil {
				a.Comment = *r.AnswerComment
			}
			if r.AnsweredBy != nil && *r.AnsweredBy != store.RequestAnsweredByOwner {
				if a.By, err = p.party(*r.AnsweredBy); err != nil {
					return nil, err
				}
			}
			v.Answer = a
		}
		if r.EscalatedAt != nil {
			e := &EscalationView{At: *r.EscalatedAt, By: protocol.EscalatedBySystem}
			if r.EscalationReason != nil {
				e.Reason = *r.EscalationReason
			}
			if r.EscalationNote != nil {
				e.Note = *r.EscalationNote
			}
			if r.EscalatedBy != nil && *r.EscalatedBy != protocol.EscalatedBySystem {
				if e.By, err = p.party(*r.EscalatedBy); err != nil {
					return nil, err
				}
			} else {
				e.ReasonText = protocol.EscalationReasonText(e.Reason)
			}
			v.Escalation = e
		}
		if r.CancelReason != nil {
			v.CancelReason = *r.CancelReason
		}
		for _, a := range files[r.ID] {
			fv := FileView{
				Attachment: protocol.Attachment{ID: a.ID, Filename: a.Filename, MediaType: a.MediaType, SizeBytes: a.SizeBytes, SHA256: a.SHA256},
				URL:        protocol.PathOwnerAttachments + "/" + a.ID,
			}
			if a.MediaType == protocol.MediaHTML {
				fv.ArtifactURL = fv.URL + protocol.PathArtifactSuffix
			}
			v.Attachments = append(v.Attachments, fv)
		}
		out = append(out, v)
	}
	return out, nil
}

// parties reads the sessions, machines and projects of views once each.
type parties struct {
	m        *Module
	ctx      context.Context
	sessions map[string]*store.Session
	machines map[string]string
	projects map[string]string
}

func (p *parties) party(lane string) (Party, error) {
	out := Party{LaneID: lane, Address: protocol.AddressLane + lane}
	s, ok := p.sessions[lane]
	if !ok {
		row, err := p.m.st.GetSession(p.ctx, lane)
		switch {
		case errors.Is(err, store.ErrNotFound):
		case err != nil:
			return out, err
		default:
			s = &row
		}
		p.sessions[lane] = s
	}
	if s == nil {
		out.Ended = true
		return out, nil
	}
	out.Handle, out.Role, out.Provider, out.Ended = s.Handle, s.Role, s.Provider, s.State == store.StateEnded
	if s.Title != nil {
		out.Name = *s.Title
	}
	if s.Handle != "" {
		out.Address = protocol.AddressHandle + s.Handle
	}
	name, ok := p.machines[s.MachineID]
	if !ok {
		if machine, err := p.m.st.GetMachine(p.ctx, s.MachineID); err == nil {
			name = machine.Name
		}
		p.machines[s.MachineID] = name
	}
	out.Machine = name
	return out, nil
}

func (p *parties) project(id string) (string, error) {
	if slug, ok := p.projects[id]; ok {
		return slug, nil
	}
	project, err := p.m.st.GetProject(p.ctx, id)
	if errors.Is(err, store.ErrNotFound) {
		p.projects[id] = ""
		return "", nil
	}
	if err != nil {
		return "", err
	}
	p.projects[id] = project.Slug
	return project.Slug, nil
}
