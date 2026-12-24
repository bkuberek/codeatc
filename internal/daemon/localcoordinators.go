package daemon

import (
	"context"
	"net/http"
	"strconv"

	"github.com/bkuberek/codeatc/internal/localapi"
	"github.com/bkuberek/codeatc/internal/protocol"
)

// registerCoordinatorRoutes adds the routes of the coordinator tools (atc_hosts, atc_launch, atc_relaunch, atc_stop, atc_command,
// atc_screen, atc_answer, atc_project) and of the owner's kill switches from `atc` (coordinators.md, "Tools" and "Kill switches"). Each
// forwards to the console as the caller atcd identified at the socket; the console decides what that caller may do.
func (d *daemon) registerCoordinatorRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET "+localapi.PathHosts, d.localHosts)
	mux.HandleFunc("POST "+localapi.PathLaunch, d.localLaunch)
	mux.HandleFunc("POST "+localapi.PathQueue, d.localQueue)
	mux.HandleFunc("POST "+localapi.PathRelaunch, d.localRelaunch)
	mux.HandleFunc("POST "+localapi.PathStop, d.localStop)
	mux.HandleFunc("POST "+localapi.PathCommand, d.localCommand)
	mux.HandleFunc("POST "+localapi.PathScreen, d.localScreen)
	mux.HandleFunc("POST "+localapi.PathAnswer, d.localAnswer)
	mux.HandleFunc("GET "+localapi.PathProject, d.localProject)
	mux.HandleFunc("POST "+localapi.PathSwitch, d.localSwitch)
	// The schedules are read here and changed nowhere on the socket (schedules.md, "Why browser only").
	mux.HandleFunc("GET "+localapi.PathSchedules, d.localSchedules)
	mux.HandleFunc("GET "+localapi.PathSchedules+"/{schedule}", d.localSchedule)
}

// forwardAs is the identity and epoch a forwarded request carries, or the refusal of a caller that is neither a
// session with a lane nor the owner at a terminal, or of an atcd with no session with the console.
func (d *daemon) forwardAs(r *http.Request) (protocol.SendFrom, int64, *protocol.Error) {
	caller := d.caller(r)
	from := protocol.SendFrom{Kind: protocol.FromOwner}
	switch caller.Kind {
	case localapi.CallerSession:
		if caller.LaneID == "" {
			return from, 0, protocol.NewError(protocol.CodeUnavailable,
				"this session has no lane yet: the console has not seen it. Try again in a few seconds").WaitFor(retryAfterOpen)
		}
		from = protocol.SendFrom{Kind: protocol.FromSession, LaneID: caller.LaneID, Generation: caller.Generation}
	case localapi.CallerOwner:
	default:
		return from, 0, protocol.NewError(protocol.CodeForbidden,
			"atcd acts only for a session or for the owner at an interactive shell: %s", caller.Reason)
	}
	epoch := d.state.currentEpoch()
	if epoch == 0 {
		return from, 0, protocol.NewError(protocol.CodeUnavailable, "atcd has no session with the console yet").WaitFor(retryAfterOpen)
	}
	return from, epoch, nil
}

// forward decodes a request body into in, and answers what call returns for the caller's identity and epoch.
func forward[In any, Out any](d *daemon, w http.ResponseWriter, r *http.Request, in *In,
	call func(ctx context.Context, from protocol.SendFrom, epoch int64) (Out, error), status func(Out) int) {
	from, epoch, refused := d.forwardAs(r)
	if refused != nil {
		protocol.WriteError(w, refused)
		return
	}
	if in != nil {
		if err := protocol.DecodeBody(w, r, in); err != nil {
			protocol.WriteError(w, err)
			return
		}
	}
	out, err := call(r.Context(), from, epoch)
	if err != nil {
		protocol.WriteError(w, d.forwardRefusal(err))
		return
	}
	protocol.WriteJSON(w, status(out), out)
}

func ok[T any](T) int { return http.StatusOK }

// localHosts answers atc_hosts. It acts as no one, so any caller may read it.
func (d *daemon) localHosts(w http.ResponseWriter, r *http.Request) {
	epoch := d.state.currentEpoch()
	if epoch == 0 {
		protocol.WriteError(w, protocol.NewError(protocol.CodeUnavailable, "atcd has no session with the console yet").WaitFor(retryAfterOpen))
		return
	}
	hosts, err := d.loop.link.Hosts(r.Context(), epoch)
	if err != nil {
		protocol.WriteError(w, d.forwardRefusal(err))
		return
	}
	protocol.WriteJSON(w, http.StatusOK, hosts)
}

// localSchedules answers `atc schedule list` and atc_schedules. It acts as no one, so any caller may read it.
func (d *daemon) localSchedules(w http.ResponseWriter, r *http.Request) {
	epoch := d.state.currentEpoch()
	if epoch == 0 {
		protocol.WriteError(w, protocol.NewError(protocol.CodeUnavailable, "atcd has no session with the console yet").WaitFor(retryAfterOpen))
		return
	}
	list, err := d.loop.link.Schedules(r.Context(), epoch)
	if err != nil {
		protocol.WriteError(w, d.forwardRefusal(err))
		return
	}
	protocol.WriteJSON(w, http.StatusOK, list)
}

// localSchedule answers `atc schedule show` and atc_schedules with a schedule: one schedule by ID or name and its
// newest runs, 1 to protocol.MaxScheduleRuns of them, protocol.DefaultScheduleRuns when ?runs is absent.
func (d *daemon) localSchedule(w http.ResponseWriter, r *http.Request) {
	runs := 0
	if text := r.URL.Query().Get("runs"); text != "" {
		n, err := strconv.Atoi(text)
		if err != nil || n < 1 || n > protocol.MaxScheduleRuns {
			protocol.WriteError(w, protocol.Invalid("runs is a number from 1 to %d", protocol.MaxScheduleRuns))
			return
		}
		runs = n
	}
	epoch := d.state.currentEpoch()
	if epoch == 0 {
		protocol.WriteError(w, protocol.NewError(protocol.CodeUnavailable, "atcd has no session with the console yet").WaitFor(retryAfterOpen))
		return
	}
	detail, err := d.loop.link.Schedule(r.Context(), epoch, r.PathValue("schedule"), runs)
	if err != nil {
		protocol.WriteError(w, d.forwardRefusal(err))
		return
	}
	protocol.WriteJSON(w, http.StatusOK, detail)
}

func (d *daemon) localLaunch(w http.ResponseWriter, r *http.Request) {
	var in protocol.LabLaunch
	forward(d, w, r, &in, func(ctx context.Context, from protocol.SendFrom, epoch int64) (protocol.LabLaunchReply, error) {
		if err := in.Validate(); err != nil {
			return protocol.LabLaunchReply{}, protocol.Invalid("%s", err)
		}
		return d.loop.link.LabLaunch(ctx, protocol.LabLaunchRequest{Epoch: epoch, From: from, LabLaunch: in})
	}, func(reply protocol.LabLaunchReply) int {
		switch {
		case reply.Queued || reply.Status == protocol.LabAwaitingApproval:
			return http.StatusAccepted
		case reply.Created:
			return http.StatusCreated
		}
		return http.StatusOK
	})
}

// localRelaunch answers atc_relaunch. Its shape is checked before it is forwarded; the console decides who may.
func (d *daemon) localRelaunch(w http.ResponseWriter, r *http.Request) {
	var in protocol.LabRelaunch
	forward(d, w, r, &in, func(ctx context.Context, from protocol.SendFrom, epoch int64) (protocol.LabLaunchReply, error) {
		if err := in.Validate(); err != nil {
			return protocol.LabLaunchReply{}, protocol.Invalid("%s", err)
		}
		return d.loop.link.LabRelaunch(ctx, protocol.LabRelaunchRequest{Epoch: epoch, From: from, LabRelaunch: in})
	}, func(reply protocol.LabLaunchReply) int {
		switch {
		case reply.Status == protocol.LabAwaitingApproval:
			return http.StatusAccepted
		case reply.Created:
			return http.StatusCreated
		}
		return http.StatusOK
	})
}

func (d *daemon) localStop(w http.ResponseWriter, r *http.Request) {
	var in protocol.LabStop
	forward(d, w, r, &in, func(ctx context.Context, from protocol.SendFrom, epoch int64) (protocol.LabStopReply, error) {
		if err := in.Validate(); err != nil {
			return protocol.LabStopReply{}, protocol.Invalid("%s", err)
		}
		return d.loop.link.LabStop(ctx, protocol.LabStopRequest{Epoch: epoch, From: from, LabStop: in})
	}, ok)
}

func (d *daemon) localCommand(w http.ResponseWriter, r *http.Request) {
	var in protocol.LabCommand
	forward(d, w, r, &in, func(ctx context.Context, from protocol.SendFrom, epoch int64) (protocol.LabCommandReply, error) {
		if err := in.Validate(); err != nil {
			return protocol.LabCommandReply{}, protocol.Invalid("%s", err)
		}
		return d.loop.link.LabCommand(ctx, protocol.LabCommandRequest{Epoch: epoch, From: from, LabCommand: in})
	}, ok)
}

func (d *daemon) localScreen(w http.ResponseWriter, r *http.Request) {
	var in protocol.LabScreen
	forward(d, w, r, &in, func(ctx context.Context, from protocol.SendFrom, epoch int64) (protocol.LabScreenReply, error) {
		if err := in.Validate(); err != nil {
			return protocol.LabScreenReply{}, protocol.Invalid("%s", err)
		}
		return d.loop.link.LabScreen(ctx, protocol.LabScreenRequest{Epoch: epoch, From: from, LabScreen: in})
	}, ok)
}

func (d *daemon) localAnswer(w http.ResponseWriter, r *http.Request) {
	var in protocol.LabAnswer
	forward(d, w, r, &in, func(ctx context.Context, from protocol.SendFrom, epoch int64) (protocol.LabAnswerReply, error) {
		if err := in.Validate(); err != nil {
			return protocol.LabAnswerReply{}, protocol.Invalid("%s", err)
		}
		return d.loop.link.LabAnswer(ctx, protocol.LabAnswerRequest{Epoch: epoch, From: from, LabAnswer: in})
	}, ok)
}

func (d *daemon) localProject(w http.ResponseWriter, r *http.Request) {
	project := r.URL.Query().Get("project")
	forward[struct{}](d, w, r, nil, func(ctx context.Context, from protocol.SendFrom, epoch int64) (protocol.ProjectSettings, error) {
		return d.loop.link.LabProject(ctx, protocol.LabProjectRequest{Epoch: epoch, From: from, Project: project})
	}, ok)
}

func (d *daemon) localSwitch(w http.ResponseWriter, r *http.Request) {
	var in protocol.LabSwitch
	forward(d, w, r, &in, func(ctx context.Context, from protocol.SendFrom, epoch int64) (protocol.Switches, error) {
		if err := in.Validate(); err != nil {
			return protocol.Switches{}, protocol.Invalid("%s", err)
		}
		if from.Kind != protocol.FromOwner {
			return protocol.Switches{}, protocol.NewError(protocol.CodeForbidden, "only the owner flips a kill switch")
		}
		return d.loop.link.LabSwitch(ctx, protocol.LabSwitchRequest{Epoch: epoch, From: from, LabSwitch: in})
	}, ok)
}

func (d *daemon) localQueue(w http.ResponseWriter, r *http.Request) {
	var in protocol.LabQueue
	forward(d, w, r, &in, func(ctx context.Context, from protocol.SendFrom, epoch int64) (protocol.QueueReply, error) {
		return d.loop.link.LabQueue(ctx, protocol.LabQueueRequest{Epoch: epoch, From: from, LabQueue: in})
	}, func(protocol.QueueReply) int { return http.StatusOK })
}
