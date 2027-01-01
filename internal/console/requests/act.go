package requests

import (
	"context"
	"net/http"

	"github.com/bkuberek/codeatc/internal/console"
	"github.com/bkuberek/codeatc/internal/console/messaging"
	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/store"
)

// postAnswer is atc_answer_request: the request's coordinator answers it (owner-requests.md, "Checks").
func (m *Module) postAnswer(w http.ResponseWriter, r *http.Request, machine store.Machine) error {
	ctx := r.Context()
	var req protocol.AnswerRequestRequest
	if err := protocol.DecodeBody(w, r, &req); err != nil {
		return err
	}
	if err := protocol.CheckEpochFrom(req.Epoch, req.From); err != nil {
		return err
	}
	if err := req.Check(); err != nil {
		return err
	}
	if req.Epoch != machine.Epoch {
		return store.ErrStaleEpoch
	}
	coordinator, err := m.caller(ctx, machine, req.From, protocol.OwnerAtShell())
	if err != nil {
		return err
	}
	request, err := m.coordinatorsRequest(r, coordinator)
	if err != nil {
		return err
	}
	index, ok := protocol.MatchOption(request.Options, req.Option)
	if !ok {
		return protocol.NoSuchOption(request.Options, req.Option)
	}
	comment, err := redactText(req.Comment, protocol.CheckComment)
	if err != nil {
		return err
	}
	answered, err := m.st.AnswerRequest(ctx, request.ID, store.RequestAnswer{
		Index: index, Comment: comment, CoordinatorLaneID: coordinator.LaneID, Owner: m.owner,
	})
	if err != nil {
		return moveRefusal(answered, err)
	}
	m.closed(answered.ID)
	protocol.WriteJSON(w, http.StatusOK, protocol.RequestActionReply{RequestID: answered.ID, State: answered.State, Option: answered.Answer()})
	return nil
}

// postEscalate is atc_escalate: the request's coordinator passes it to the owner.
func (m *Module) postEscalate(w http.ResponseWriter, r *http.Request, machine store.Machine) error {
	ctx := r.Context()
	var req protocol.EscalateRequestRequest
	if err := protocol.DecodeBody(w, r, &req); err != nil {
		return err
	}
	if err := protocol.CheckEpochFrom(req.Epoch, req.From); err != nil {
		return err
	}
	if err := protocol.CheckNote(req.Note); err != nil {
		return err
	}
	if req.Epoch != machine.Epoch {
		return store.ErrStaleEpoch
	}
	coordinator, err := m.caller(ctx, machine, req.From, protocol.OwnerAtShell())
	if err != nil {
		return err
	}
	request, err := m.coordinatorsRequest(r, coordinator)
	if err != nil {
		return err
	}
	note, err := redactText(req.Note, protocol.CheckNote)
	if err != nil {
		return err
	}
	escalated, err := m.st.EscalateRequest(ctx, request.ID, coordinator.LaneID, note)
	if err != nil {
		return moveRefusal(escalated, err)
	}
	m.poke()
	protocol.WriteJSON(w, http.StatusOK, protocol.RequestActionReply{RequestID: escalated.ID, State: escalated.State})
	return nil
}

// coordinatorsRequest reads the request of the route and checks that the caller is the coordinator it waits on.
func (m *Module) coordinatorsRequest(r *http.Request, coordinator store.Session) (store.Request, error) {
	request, err := m.loadRequest(r.Context(), r.PathValue("request_id"))
	if err != nil {
		return store.Request{}, err
	}
	switch {
	case request.CoordinatorLaneID == nil || *request.CoordinatorLaneID != coordinator.LaneID:
		return store.Request{}, protocol.NewError(protocol.CodeForbidden, "request %s is not one this coordinator may answer", request.ID)
	case !request.Open():
		return store.Request{}, closedRefusal(request)
	case request.State != store.RequestAtCoordinator:
		return store.Request{}, escalatedRefusal(request)
	}
	return request, nil
}

// postCancel is atc_cancel_request: the asker cancels its own open request.
func (m *Module) postCancel(w http.ResponseWriter, r *http.Request, machine store.Machine) error {
	ctx := r.Context()
	var req protocol.CancelRequestRequest
	if err := protocol.DecodeBody(w, r, &req); err != nil {
		return err
	}
	if err := protocol.CheckEpochFrom(req.Epoch, req.From); err != nil {
		return err
	}
	if req.Epoch != machine.Epoch {
		return store.ErrStaleEpoch
	}
	asker, err := m.caller(ctx, machine, req.From, protocol.OwnerAtShell())
	if err != nil {
		return err
	}
	request, err := m.loadRequest(ctx, r.PathValue("request_id"))
	if err != nil {
		return err
	}
	switch {
	case request.AskerLaneID != asker.LaneID:
		return protocol.NewError(protocol.CodeForbidden, "request %s is not this session's to cancel", request.ID)
	case !request.Open():
		return closedRefusal(request)
	}
	canceled, err := m.st.CancelRequest(ctx, request.ID)
	if err != nil {
		return moveRefusal(canceled, err)
	}
	m.closed(canceled.ID)
	protocol.WriteJSON(w, http.StatusOK, protocol.RequestActionReply{RequestID: canceled.ID, State: canceled.State})
	return nil
}

// postOwnerAnswer is the owner's answer from the Approvals page, or from an alert's button: of a request at the
// owner, or of one still at a coordinator, in its place.
func (m *Module) postOwnerAnswer(w http.ResponseWriter, r *http.Request, _ console.Owner) error {
	ctx := r.Context()
	var in protocol.OwnerAnswerBody
	if err := protocol.DecodeBody(w, r, &in); err != nil {
		return err
	}
	if err := in.Check(); err != nil {
		return err
	}
	if in.Source == protocol.AnswerSourceNotification {
		if err := m.checkNotificationActions(ctx); err != nil {
			return err
		}
	}
	request, err := m.loadRequest(ctx, r.PathValue("id"))
	if err != nil {
		return err
	}
	if !request.Open() {
		return closedRefusal(request)
	}
	index, err := ownerAnswerIndex(request, in)
	if err != nil {
		return err
	}
	comment, err := redactText(in.Comment, protocol.CheckComment)
	if err != nil {
		return err
	}
	answered, err := m.st.AnswerRequest(ctx, request.ID, store.RequestAnswer{Index: index, Comment: comment, Owner: m.owner, Source: in.Source})
	if err != nil {
		return moveRefusal(answered, err)
	}
	m.closed(answered.ID)
	view, err := m.views(ctx, []store.Request{answered})
	if err != nil {
		return err
	}
	protocol.WriteJSON(w, http.StatusOK, map[string]any{"request": view[0]})
	return nil
}

// ownerAnswerIndex is the option an owner's answer names: its label, or its choice for a request of kind approval whose
// two options are an approving and a refusing label (notifications.md, "Answering from an alert"). A choice on any
// other request is refused, so a button never answers an option nobody mapped.
func ownerAnswerIndex(request store.Request, in protocol.OwnerAnswerBody) (int, error) {
	if in.Choice == "" {
		index, ok := protocol.MatchOption(request.Options, in.Option)
		if !ok {
			return 0, protocol.NoSuchOption(request.Options, in.Option)
		}
		return index, nil
	}
	approve, deny, ok := protocol.ApproveDenyOptions(request.Options)
	if request.Kind != protocol.RequestApproval || !ok {
		return 0, protocol.Invalid("request %s is not an approval whose options are approve and deny: answer with one of its options", request.ID)
	}
	if in.Choice == protocol.ChoiceApprove {
		return approve, nil
	}
	return deny, nil
}

// checkNotificationActions refuses an answer from an alert's button while the owner's notification_actions setting is
// off.
func (m *Module) checkNotificationActions(ctx context.Context) error {
	s, err := m.st.GetSettings(ctx)
	if err != nil {
		return err
	}
	if !s.NotificationActions {
		return protocol.NewError(protocol.CodeForbidden, "answering from notifications is off: turn on Answer from notifications in Settings")
	}
	return nil
}

// redactText takes credentials out of a note or a comment and checks its shape again on what would be stored.
func redactText(s string, check func(string) *protocol.Error) (string, error) {
	out, redacted := messaging.Redact(s)
	if !redacted {
		return out, nil
	}
	if err := check(out); err != nil {
		return "", err
	}
	return out, nil
}
