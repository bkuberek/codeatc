package daemon

import (
	"errors"
	"net/http"
	"time"

	"github.com/bkuberek/codeatc/internal/localapi"
	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/protocol/link"
)

// registerMessageRoutes adds the routes of `atc send`, `atc sessions` and `atc mcp` (messaging.md, "Sending").
// Each starts from the caller that atcd identified at the socket: a request never says who it is.
func (d *daemon) registerMessageRoutes(mux *http.ServeMux) {
	mux.HandleFunc("POST "+localapi.PathSend, d.localSend)
	mux.HandleFunc("GET "+localapi.PathSessions, d.localSessions)
	mux.HandleFunc("GET "+localapi.PathWaiting, func(w http.ResponseWriter, r *http.Request) { d.localWaiting(w, r, false) })
	mux.HandleFunc("POST "+localapi.PathWaiting, func(w http.ResponseWriter, r *http.Request) { d.localWaiting(w, r, true) })
}

// localWaiting answers with the messages atcd holds for the calling session that no turn of it has taken yet
// (messaging.md, "Waiting messages"). It is read from the delivery's memory and touches neither the journal nor the
// console, because a Codex session's hook asks after every tool call. Only a session with a lane has messages.
func (d *daemon) localWaiting(w http.ResponseWriter, r *http.Request, notice bool) {
	caller := d.caller(r)
	if caller.Kind != localapi.CallerSession || caller.LaneID == "" {
		protocol.WriteError(w, protocol.NewError(protocol.CodeForbidden,
			"only a session that the console knows has messages waiting: %s", callerText(caller)))
		return
	}
	waiting := localapi.Waiting{Messages: []localapi.WaitingMessage{}}
	if source, ok := d.cfg.Delivery.(WaitingSource); ok {
		if got := source.Waiting(caller.LaneID, caller.Generation, notice); got != nil {
			waiting.Messages = got
		}
	}
	protocol.WriteJSON(w, http.StatusOK, waiting)
}

// callerText says what a caller that is no session with a lane is.
func callerText(caller localapi.Caller) string {
	switch {
	case caller.Kind == localapi.CallerSession:
		return "this session has no lane yet"
	case caller.Reason != "":
		return caller.Reason
	}
	return "the caller is " + string(caller.Kind)
}

// retryAfterOpen is what a caller is told to wait when atcd has no session with the console yet.
const retryAfterOpen = 5 * time.Second

// currentEpoch is the epoch of the session atcd has open with the console, 0 before the first one opens.
func (s *linkState) currentEpoch() int64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.epoch
}

// localSend forwards a send to the console as the session or the owner at the other end of the socket. The
// console checks the sender against its own rows and applies the guards; atcd's part is to say who is asking, and
// to refuse a caller that is neither a session nor the owner.
func (d *daemon) localSend(w http.ResponseWriter, r *http.Request) {
	caller := d.caller(r)
	from := protocol.SendFrom{Kind: protocol.FromOwner}
	switch caller.Kind {
	case localapi.CallerSession:
		if caller.LaneID == "" {
			protocol.WriteError(w, protocol.NewError(protocol.CodeUnavailable,
				"this session has no lane yet: the console has not seen it, so it cannot send. Try again in a few seconds").WaitFor(retryAfterOpen))
			return
		}
		from = protocol.SendFrom{Kind: protocol.FromSession, LaneID: caller.LaneID, Generation: caller.Generation}
	case localapi.CallerOwner:
	default:
		protocol.WriteError(w, protocol.NewError(protocol.CodeForbidden,
			"atcd sends only for a session or for the owner at an interactive shell: %s", caller.Reason))
		return
	}
	var req localapi.SendRequest
	if err := protocol.DecodeBody(w, r, &req); err != nil {
		protocol.WriteError(w, err)
		return
	}
	body := req.SendBody
	if len(body.Attachments) > 0 {
		protocol.WriteError(w, protocol.Invalid("attach files by their paths, in attach"))
		return
	}
	if refusal := body.Refusal(); refusal != nil {
		protocol.WriteError(w, refusal)
		return
	}
	files, err := d.openAttachments(req.Attach)
	if err != nil {
		protocol.WriteError(w, err)
		return
	}
	defer closeAttachments(files)
	epoch := d.state.currentEpoch()
	if epoch == 0 {
		protocol.WriteError(w, protocol.NewError(protocol.CodeUnavailable, "atcd has no session with the console yet").WaitFor(retryAfterOpen))
		return
	}
	if len(files) > 0 {
		if body.Attachments, err = d.uploadAttachments(r.Context(), epoch, from, files); err != nil {
			protocol.WriteError(w, d.forwardRefusal(err))
			return
		}
	}
	reply, err := d.loop.link.SendMessage(r.Context(), protocol.SendRequest{Epoch: epoch, From: from, SendBody: body})
	if err != nil {
		protocol.WriteError(w, d.forwardRefusal(err))
		return
	}
	status := http.StatusCreated
	if reply.Duplicate {
		status = http.StatusOK
	}
	protocol.WriteJSON(w, status, reply)
}

// localSessions answers with the directory of addresses. It is no act of anyone, so any caller may read it.
func (d *daemon) localSessions(w http.ResponseWriter, r *http.Request) {
	caller := d.caller(r)
	epoch := d.state.currentEpoch()
	if epoch == 0 {
		protocol.WriteError(w, protocol.NewError(protocol.CodeUnavailable, "atcd has no session with the console yet").WaitFor(retryAfterOpen))
		return
	}
	directory, err := d.loop.link.Directory(r.Context(), epoch)
	if err != nil {
		protocol.WriteError(w, d.forwardRefusal(err))
		return
	}
	if caller.Kind == localapi.CallerSession {
		for i := range directory.Sessions {
			directory.Sessions[i].Self = directory.Sessions[i].LaneID == caller.LaneID
		}
	}
	protocol.WriteJSON(w, http.StatusOK, directory)
}

// forwardRefusal turns what the console answered into what a local caller is told. A refusal about the message
// (an address, a guard, a recipient) passes through, for the caller can act on it. A failure of the link itself is
// not the caller's to act on, and says only that atcd cannot reach the console now.
func (d *daemon) forwardRefusal(err error) error {
	var refused *protocol.Error
	switch {
	case errors.As(err, &refused):
		switch refused.Detail.Code {
		case protocol.CodeBadCredential:
			return protocol.NewError(protocol.CodeUnavailable, "the console refused this machine's credential: join again with atcd join")
		case protocol.CodeStaleEpoch, protocol.CodeUnavailable, protocol.CodeInternal, protocol.CodeProtocol:
			return protocol.NewError(protocol.CodeUnavailable, "the console cannot take the message now; atcd is opening a new session or the console is failing").WaitFor(retryAfterOpen)
		}
		return refused
	case errors.Is(err, link.ErrUnreachable):
		return protocol.NewError(protocol.CodeUnavailable, "the console cannot be reached from this machine").WaitFor(retryAfterOpen)
	}
	// Whatever else went wrong stays in atcd's log: the caller can do nothing with it.
	d.log.Warn("a request of the local socket could not be forwarded to the console", "error", err)
	return protocol.NewError(protocol.CodeUnavailable, "atcd could not talk to the console; see atcd's log")
}
