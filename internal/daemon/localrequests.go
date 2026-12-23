package daemon

import (
	"bytes"
	"context"
	"net/http"
	"path/filepath"

	"github.com/bkuberek/codeatc/internal/localapi"
	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/protocol/link"
)

// registerRequestRoutes adds the routes of the owner-request tools: atc_ask, atc_answer_request, atc_escalate and
// atc_cancel_request, and `atc ask` and `atc request` (owner-requests.md, "Tools and commands"). Each starts from the
// caller that atcd identified at the socket, and forwards to the console as that caller: the owner at a shell is
// forwarded too, as the owner, so that the console answers its refusal.
func (d *daemon) registerRequestRoutes(mux *http.ServeMux) {
	mux.HandleFunc("POST "+localapi.PathRequests, d.localAsk)
	mux.HandleFunc("POST "+localapi.RequestPath("{request_id}", localapi.PathRequestAnswer), d.localAnswerRequest)
	mux.HandleFunc("POST "+localapi.RequestPath("{request_id}", localapi.PathRequestEscalate), d.localEscalateRequest)
	mux.HandleFunc("POST "+localapi.RequestPath("{request_id}", localapi.PathRequestCancel), d.localCancelRequest)
}

// localAsk forwards an ask. atcd's part is to say who asks, to refuse a request of no shape before anything leaves
// the machine, and to snapshot the files it names and upload them as the asker (owner-requests.md, "Files"); the
// console routes, limits and stores.
func (d *daemon) localAsk(w http.ResponseWriter, r *http.Request) {
	from, epoch, refused := d.forwardAs(r)
	if refused != nil {
		protocol.WriteError(w, refused)
		return
	}
	var req localapi.AskRequest
	if err := protocol.DecodeBody(w, r, &req); err != nil {
		protocol.WriteError(w, err)
		return
	}
	ask := req.RequestAsk
	if len(ask.Attachments) > 0 {
		protocol.WriteError(w, protocol.Invalid("attach files by their paths, in files"))
		return
	}
	if refusal := protocol.CheckRequest(ask); refusal != nil {
		protocol.WriteError(w, refusal)
		return
	}
	// The owner at a shell asks none, and has no working directory to read files against: the console says so.
	if from.Kind == protocol.FromSession && len(req.Files) > 0 {
		ids, err := d.uploadRequestFiles(r.Context(), d.caller(r), from, epoch, req.Files)
		if err != nil {
			protocol.WriteError(w, d.forwardRefusal(err))
			return
		}
		ask.Attachments = ids
	}
	reply, err := d.loop.link.AskRequest(r.Context(), protocol.AskRequest{Epoch: epoch, From: from, RequestAsk: ask})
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

// uploadRequestFiles snapshots the files of an ask and uploads them as the asker, and answers the IDs the console
// gave. Nothing is uploaded unless every file passed, and the total is within the limit.
func (d *daemon) uploadRequestFiles(ctx context.Context, caller localapi.Caller, from protocol.SendFrom, epoch int64, paths []string) ([]string, error) {
	if len(paths) > protocol.MaxRequestFiles {
		return nil, protocol.Invalid("a request carries at most %d files, and this one names %d", protocol.MaxRequestFiles, len(paths))
	}
	rules := d.attachRules()
	var (
		uploads []link.Upload
		total   int
	)
	for _, given := range paths {
		abs, err := d.requestFilePath(caller, given)
		if err != nil {
			return nil, err
		}
		file, err := rules.Snapshot(abs, false)
		if err != nil {
			return nil, err
		}
		total += len(file.Data)
		uploads = append(uploads, link.Upload{Name: file.Name, Body: bytes.NewReader(file.Data)})
	}
	if total > protocol.MaxRequestFilesTotal {
		return nil, protocol.NewError(protocol.CodeTooLarge, "the files of a request are at most %d MiB together, and these are %d MiB",
			protocol.MaxRequestFilesTotal>>20, (total+(1<<20)-1)>>20)
	}
	return d.upload(ctx, epoch, from, uploads)
}

// requestFilePath is the absolute path of a file an ask names: an absolute path as it is, and a relative one read
// against the working directory of the asking session, as the discovery snapshot holds it, not against the
// directory `atc` runs in.
func (d *daemon) requestFilePath(caller localapi.Caller, given string) (string, error) {
	if filepath.IsAbs(given) {
		return filepath.Clean(given), nil
	}
	cwd := d.sessionCWD(caller)
	if cwd == "" {
		return "", protocol.Invalid("%s is relative, and atcd does not know this session's working directory: name the file by its absolute path", given)
	}
	return filepath.Join(cwd, given), nil
}

// sessionCWD is the working directory discovery reports for the session of a caller: the row of its lane, and of
// its own process when the lane has more than one live row. It is empty when discovery has no such row.
func (d *daemon) sessionCWD(caller localapi.Caller) string {
	if caller.LaneID == "" {
		return ""
	}
	rows, _ := d.cfg.Source.Snapshot()
	cwd := ""
	for _, row := range rows {
		if string(row.LaneID) != caller.LaneID || row.State == protocol.StateEnded || row.CWD == "" {
			continue
		}
		if caller.SessionPID != 0 && row.PID == caller.SessionPID {
			return row.CWD
		}
		if cwd == "" {
			cwd = row.CWD
		}
	}
	return cwd
}

// requestID reads the ID the path of an action names, and refuses what is none.
func requestID(r *http.Request) (string, *protocol.Error) {
	id := r.PathValue("request_id")
	if !protocol.ValidULID(id) {
		return "", protocol.Invalid("a request is named by its ID, a ULID")
	}
	return id, nil
}

func (d *daemon) localAnswerRequest(w http.ResponseWriter, r *http.Request) {
	id, bad := requestID(r)
	if bad != nil {
		protocol.WriteError(w, bad)
		return
	}
	var body protocol.RequestAnswerBody
	forward(d, w, r, &body, func(ctx context.Context, from protocol.SendFrom, epoch int64) (protocol.RequestActionReply, error) {
		if err := body.Check(); err != nil {
			return protocol.RequestActionReply{}, err
		}
		return d.loop.link.AnswerRequest(ctx, id, protocol.AnswerRequestRequest{Epoch: epoch, From: from, RequestAnswerBody: body})
	}, ok)
}

func (d *daemon) localEscalateRequest(w http.ResponseWriter, r *http.Request) {
	id, bad := requestID(r)
	if bad != nil {
		protocol.WriteError(w, bad)
		return
	}
	var body protocol.RequestEscalateBody
	forward(d, w, r, &body, func(ctx context.Context, from protocol.SendFrom, epoch int64) (protocol.RequestActionReply, error) {
		if err := protocol.CheckNote(body.Note); err != nil {
			return protocol.RequestActionReply{}, err
		}
		return d.loop.link.EscalateRequest(ctx, id, protocol.EscalateRequestRequest{Epoch: epoch, From: from, RequestEscalateBody: body})
	}, ok)
}

func (d *daemon) localCancelRequest(w http.ResponseWriter, r *http.Request) {
	id, bad := requestID(r)
	if bad != nil {
		protocol.WriteError(w, bad)
		return
	}
	forward[struct{}](d, w, r, nil, func(ctx context.Context, from protocol.SendFrom, epoch int64) (protocol.RequestActionReply, error) {
		return d.loop.link.CancelRequest(ctx, id, protocol.CancelRequestRequest{Epoch: epoch, From: from})
	}, ok)
}
