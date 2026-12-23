package daemon

import (
	"context"
	"net/http"
	"os"

	"github.com/bkuberek/codeatc/internal/daemon/localsock"
	"github.com/bkuberek/codeatc/internal/localapi"
	"github.com/bkuberek/codeatc/internal/protocol"
)

// localHandler is the request API of the local socket (security.md, "Local socket"). It answers what atcd knows
// of itself, and identifies each caller from the socket's peer credentials. `atc` and `atc mcp` build on it: the
// messaging, launch and stop requests of later tasks are more routes on this handler, and each starts from
// d.caller, which no request can override.
func (d *daemon) localHandler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET "+localapi.PathStatus, func(w http.ResponseWriter, r *http.Request) {
		protocol.WriteJSON(w, http.StatusOK, d.status(r.Context(), d.caller(r)))
	})
	mux.HandleFunc("GET "+localapi.PathWhoami, func(w http.ResponseWriter, r *http.Request) {
		protocol.WriteJSON(w, http.StatusOK, d.caller(r))
	})
	d.registerMessageRoutes(mux)
	d.registerCoordinatorRoutes(mux)
	d.registerRequestRoutes(mux)
	d.registerWorkRoutes(mux)
	return mux
}

// caller identifies the process that made a request: the process at the other end of the socket, and the
// session it descends from, if any. A request that did not come over the socket is refused.
func (d *daemon) caller(r *http.Request) localapi.Caller {
	peer, ok := localsock.PeerFrom(r.Context())
	if !ok {
		return localapi.Caller{Kind: localapi.CallerRefused, Reason: "the request did not come over the socket"}
	}
	return d.resolver.Resolve(peer)
}

// status is what `atc status` shows.
func (d *daemon) status(ctx context.Context, caller localapi.Caller) localapi.Status {
	status := localapi.Status{
		Version: d.cfg.Version, PID: os.Getpid(), StartedAt: d.startedAt.UnixMilli(),
		Console: d.state.console(), Warnings: d.machine.Warnings(), Caller: caller,
	}
	status.Machine.ID, status.Machine.Name = d.identity.MachineID, d.identity.Name
	rows, complete := d.cfg.Source.Snapshot()
	for _, row := range rows {
		if row.State != protocol.StateEnded {
			status.Sessions++
		}
	}
	_, none := d.cfg.Source.(NoSource)
	status.Discovery, status.DiscoveryComplete = !none, complete
	// The cursor is read first. The loop confirms in the journal and then moves the cursor, so a cursor that has
	// moved is a confirmation the journal's own count already shows; read after the count, it could say events
	// were confirmed that the count still has pending.
	confirmed := d.state.confirmed.Load()
	if stats, err := d.journal.Stats(ctx); err == nil {
		status.Events = localapi.EventsStatus{LastSeq: stats.LastSeq, Confirmed: confirmed, Pending: stats.Pending}
	}
	d.otlpMu.Lock()
	status.OTLP = localapi.OTLPStatus{Addr: d.otlpAddr, Listening: d.otlpUp}
	d.otlpMu.Unlock()
	return status
}
