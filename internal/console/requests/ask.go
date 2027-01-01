package requests

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/bkuberek/codeatc/internal/console/messaging"
	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/store"
)

// postAsk is atc_ask, as atcd forwards it, with its checks in the order of owner-requests.md, "Checks" (the files
// were checked by atcd before it uploaded them).
func (m *Module) postAsk(w http.ResponseWriter, r *http.Request, machine store.Machine) error {
	ctx := r.Context()
	var req protocol.AskRequest
	if err := protocol.DecodeBody(w, r, &req); err != nil {
		return err
	}
	if err := protocol.CheckEpochFrom(req.Epoch, req.From); err != nil {
		return err
	}
	if err := protocol.CheckRequest(req.RequestAsk); err != nil {
		return err
	}
	if req.Epoch != machine.Epoch {
		return store.ErrStaleEpoch
	}
	asker, err := m.caller(ctx, machine, req.From, protocol.OwnerAsksNone())
	if err != nil {
		return err
	}
	if prior, err := m.st.GetRequest(ctx, req.ID); err == nil {
		if prior.AskerLaneID != asker.LaneID {
			return protocol.Invalid("this request ID is in use")
		}
		return m.answerAsk(ctx, w, http.StatusOK, prior, false, true)
	} else if !errors.Is(err, store.ErrNotFound) {
		return err
	}
	if refusal, err := m.limit(ctx, m.st.Queries, asker); err != nil {
		return err
	} else if refusal != nil {
		return m.refuseLimit(ctx, asker, refusal)
	}
	if err := m.checkFiles(ctx, asker, req.Attachments); err != nil {
		return err
	}
	ask, redacted, err := redactAsk(req.RequestAsk)
	if err != nil {
		return err
	}
	expiresAt := m.now().Add(ask.Expiry()).UnixMilli()
	// The caller and the limit are read again, and the route decided, in the transaction that stores the request,
	// which every write of the store serializes: an end or a /clear of the asker or of its coordinator, or another
	// ask of the lane, committed after the checks above is seen here, and one after this transaction sees the request
	// (owner-requests.md, "Checks").
	var created store.CreatedRequest
	var limitRefusal *protocol.Error
	err = m.st.InTx(ctx, func(ctx context.Context, tx *store.Tx) error {
		limitRefusal = nil
		created = store.CreatedRequest{}
		asker, err := callerIn(ctx, tx.Queries, machine, req.From, protocol.OwnerAsksNone())
		if err != nil {
			return err
		}
		// A retry of an ask that a concurrent call stored is answered as a duplicate, before the limit counts the
		// request it repeats (owner-requests.md, "Checks": a retry after a lost answer asks once).
		if prior, err := tx.GetRequest(ctx, req.ID); err == nil {
			if prior.AskerLaneID != asker.LaneID {
				return protocol.Invalid("this request ID is in use")
			}
			created = store.CreatedRequest{Request: prior}
			return nil
		} else if !errors.Is(err, store.ErrNotFound) {
			return err
		}
		if limitRefusal, err = m.limit(ctx, tx.Queries, asker); err != nil {
			return err
		} else if limitRefusal != nil {
			return limitRefusal
		}
		route, err := m.route(ctx, tx.Queries, asker)
		if err != nil {
			return err
		}
		body := protocol.RequestBody(protocol.RequestText{
			ID: ask.ID, Kind: ask.Kind, ExpiresAt: expiresAt, Question: ask.Question, Options: ask.Options, Detail: ask.Detail,
			ForCoordinator: route.coordinator != nil,
		})
		if len(body) > protocol.MaxMessageBody {
			return protocol.NewError(protocol.CodeTooLarge,
				"the request's message is %d bytes after credentials are taken out, and at most %d fit: shorten the detail", len(body), protocol.MaxMessageBody)
		}
		n := store.NewRequest{
			ID: ask.ID, AskerLaneID: asker.LaneID, AskerGeneration: asker.Generation, Kind: ask.Kind, Item: ask.Item, Question: ask.Question,
			Options: ask.Options, Detail: ask.Detail, ExpiresAt: expiresAt, Attachments: ask.Attachments, Redacted: redacted,
		}
		if asker.ProjectID != nil {
			n.ProjectID = *asker.ProjectID
		}
		if c := route.coordinator; c != nil {
			n.CoordinatorLaneID, n.CoordinatorGeneration, n.CoordinatorAddress = c.LaneID, c.Generation, route.address
		}
		if created, err = tx.CreateRequest(ctx, n); err != nil {
			return err
		}
		if len(created.Copies) > 0 {
			return m.msgs.ShareFiles(created.Files, created.Copies)
		}
		return nil
	})
	if limitRefusal != nil {
		// The owner's notice is written after the rollback, as the messaging guards write theirs.
		return m.refuseLimit(ctx, asker, limitRefusal)
	}
	if errors.Is(err, store.ErrInvalid) {
		return protocol.Invalid("%s", strings.TrimPrefix(err.Error(), store.ErrInvalid.Error()+": "))
	}
	if err != nil {
		return err
	}
	if !created.Created {
		return m.answerAsk(ctx, w, http.StatusOK, created.Request, false, true)
	}
	m.push(created.Request.ID, created.Request.ExpiresAt)
	m.poke()
	return m.answerAsk(ctx, w, http.StatusCreated, created.Request, redacted, false)
}

// answerAsk writes the answer of an ask: where the request went (coordinator:<slug>, or coordinator:<slug>/<stream>
// for a stream's coordinator), and when it expires.
func (m *Module) answerAsk(ctx context.Context, w http.ResponseWriter, status int, r store.Request, redacted, duplicate bool) error {
	to := protocol.AddressOwner
	if r.CoordinatorLaneID != nil && r.EscalatedAt == nil {
		to = "coordinator"
		if r.ProjectID != nil {
			if p, err := m.st.GetProject(ctx, *r.ProjectID); err == nil {
				to = m.coordinatorAddress(ctx, p, *r.CoordinatorLaneID)
			}
		}
	}
	protocol.WriteJSON(w, status, protocol.AskReply{
		RequestID: r.ID, ThreadID: r.ID, State: r.State, To: to, ExpiresAt: r.ExpiresAt, Redacted: redacted, Duplicate: duplicate,
	})
	return nil
}

// limit applies the limits of one asking lane, read through q: 3 open requests and 10 an hour, counted in one read.
// It returns the refusal, if any, which refuseLimit answers.
func (m *Module) limit(ctx context.Context, q *store.Queries, asker store.Session) (*protocol.Error, error) {
	now := m.now()
	counts, err := q.CountAskerRequests(ctx, asker.LaneID, now.Add(-requestWindow).UnixMilli())
	if err != nil {
		return nil, err
	}
	var refusal *protocol.Error
	switch {
	case counts.Open >= maxOpenRequests:
		refusal = protocol.NewError(protocol.CodeLimitReached,
			"%d requests wait for an answer: cancel one or wait for one", counts.Open)
	case counts.LastHour >= maxRequestsPerHour:
		wait := requestWindow
		if counts.Oldest != nil {
			wait = max(time.Duration(*counts.Oldest+requestWindow.Milliseconds()-now.UnixMilli())*time.Millisecond, time.Second)
		}
		refusal = protocol.NewError(protocol.CodeLimitReached,
			"you asked %d requests in the last hour, and the limit is %d: wait", counts.LastHour, maxRequestsPerHour).WaitFor(wait)
	default:
		return nil, nil
	}
	return refusal, nil
}

// refuseLimit answers a refusal of limit. The first refusal of a lane in an hour puts a notice in the owner's inbox,
// in a transaction of its own: never inside the ask's.
func (m *Module) refuseLimit(ctx context.Context, asker store.Session, refusal *protocol.Error) error {
	if m.noticeDue("limit|" + asker.LaneID) {
		m.notifyOwner(ctx, asker.LaneID, fmt.Sprintf("Session %s (lane:%s) reached its limit of owner requests: %s.",
			askerName(asker), asker.LaneID, refusal.Detail.Message))
	}
	return refusal
}

func askerName(s store.Session) string {
	if s.Handle != "" {
		return s.Handle
	}
	if s.Title != nil && *s.Title != "" {
		return *s.Title
	}
	return s.Provider + " session"
}

// checkFiles checks the uploads an ask names: each an upload of the asker that nothing has claimed, at most 5 and
// 25 MiB together. The claim in the ask's transaction checks again, so two asks cannot claim one file.
func (m *Module) checkFiles(ctx context.Context, asker store.Session, ids []string) error {
	var total int64
	now := m.now().UnixMilli()
	for _, id := range ids {
		a, err := m.st.GetAttachment(ctx, id)
		if errors.Is(err, store.ErrNotFound) {
			return protocol.Invalid("attachment %s is no upload of this session: upload the file again", id)
		}
		if err != nil {
			return err
		}
		if a.MessageID != nil || a.RequestID != nil || a.UploadedByKind != store.FromSession || a.UploadedByID != asker.LaneID || a.ExpiresAt <= now {
			return protocol.Invalid("attachment %s is no upload of this session that waits for its request: upload the file again", id)
		}
		total += a.SizeBytes
	}
	if total > protocol.MaxRequestFilesTotal {
		return protocol.NewError(protocol.CodeTooLarge, "the files of a request hold at most %d MiB together, and these hold %d bytes",
			protocol.MaxRequestFilesTotal>>20, total)
	}
	return nil
}

// redactAsk takes credentials out of the question, the options and the detail, and checks the shapes again on what
// would be stored.
func redactAsk(a protocol.RequestAsk) (protocol.RequestAsk, bool, error) {
	var redacted bool
	redact := func(s string) string {
		out, did := messaging.Redact(s)
		redacted = redacted || did
		return out
	}
	a.Question = redact(a.Question)
	options := make([]string, len(a.Options))
	for i, o := range a.Options {
		options[i] = redact(o)
	}
	a.Options = options
	a.Detail = redact(a.Detail)
	a.Item = redact(a.Item)
	if !redacted {
		return a, false, nil
	}
	if err := protocol.CheckQuestion(a.Question); err != nil {
		return a, true, err
	}
	if err := protocol.CheckOptions(a.Options); err != nil {
		return a, true, err
	}
	if err := protocol.CheckDetail(a.Detail); err != nil {
		return a, true, err
	}
	if err := protocol.CheckRequestItem(a.Item); err != nil {
		return a, true, err
	}
	return a, true, nil
}

// route is where a request goes.
type route struct {
	// coordinator is the coordinator it waits on, nil for the owner; address names it (coordinator:<slug>).
	coordinator *store.Session
	address     string
}

// route decides where an ask goes (owner-requests.md, "Who asks, and where it goes"): for a worker a coordinator
// launched and for a session of a project role, to its stream's live coordinator when it has a stream and that
// coordinator can receive a message, else to the project's when it can; to the owner for everyone else. It reads through
// q: the ask's transaction, so the coordinator and its generation are the ones that transaction's end, /clear or
// escalation would see.
func (m *Module) route(ctx context.Context, q *store.Queries, asker store.Session) (route, error) {
	// A role's session asks its project's coordinator too, whoever launched it (roles.md, "Who may do what").
	roleSession := !protocol.BuiltinRole(asker.Role)
	if asker.ProjectID == nil || !roleSession && (asker.Role != store.RoleWorker || asker.CoordinatorLaneID == nil) {
		return route{}, nil
	}
	project, err := q.GetProject(ctx, *asker.ProjectID)
	if errors.Is(err, store.ErrNotFound) {
		return route{}, nil
	}
	if err != nil {
		return route{}, err
	}
	d, err := messaging.LoadDirectory(ctx, q)
	if err != nil {
		return route{}, err
	}
	if asker.StreamID != nil {
		streams, err := q.StreamsByID(ctx, []string{*asker.StreamID})
		if err != nil {
			return route{}, err
		}
		if stream, ok := streams[*asker.StreamID]; ok && stream.ProjectID == project.ID {
			found := d.Coordinators(project, stream.ID, asker.LaneID)
			if c, ok := messaging.NamedCoordinator(found, stream.CoordinatorLaneID); ok && answers(c) {
				return route{coordinator: &c, address: protocol.StreamCoordinatorAddress(project.Slug, stream.Slug)}, nil
			}
		}
	}
	c, ok := messaging.NamedCoordinator(d.Coordinators(project, "", asker.LaneID), project.CoordinatorLaneID)
	if !ok || !answers(c) {
		return route{}, nil
	}
	return route{coordinator: &c, address: protocol.AddressCoordinator + project.Slug}, nil
}

// coordinatorAddress is how an answer names the coordinator a request went to: coordinator:<slug>/<stream> for a
// stream's coordinator, else coordinator:<slug>.
func (m *Module) coordinatorAddress(ctx context.Context, p store.Project, lane string) string {
	if c, err := m.st.GetSession(ctx, lane); err == nil {
		if id := c.CoordinatedStream(p); id != "" {
			if streams, err := m.st.StreamsByID(ctx, []string{id}); err == nil {
				if s, ok := streams[id]; ok {
					return protocol.StreamCoordinatorAddress(p.Slug, s.Slug)
				}
			}
		}
	}
	return protocol.AddressCoordinator + p.Slug
}

// answers says a live coordinator can take a request now: it has started and can receive a message.
func answers(c store.Session) bool {
	return c.State != store.StatePending && canReceive(c)
}

func canReceive(s store.Session) bool {
	ok, _ := messaging.CanReceive(s)
	return ok
}
