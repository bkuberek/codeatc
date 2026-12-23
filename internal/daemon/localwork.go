package daemon

import (
	"net/http"

	"github.com/bkuberek/codeatc/internal/localapi"
	"github.com/bkuberek/codeatc/internal/protocol"
)

// localProgress forwards atc_progress as the caller atcd identified at the socket (work.md, "atc_progress"). atcd
// refuses a body of no shape before anything leaves the machine; the console checks who calls, the item and the
// limit, and writes only a change.
func (d *daemon) localProgress(w http.ResponseWriter, r *http.Request) {
	from, epoch, refused := d.forwardAs(r)
	if refused != nil {
		protocol.WriteError(w, refused)
		return
	}
	var body protocol.ProgressBody
	if err := protocol.DecodeBody(w, r, &body); err != nil {
		protocol.WriteError(w, err)
		return
	}
	if err := body.Check(); err != nil {
		protocol.WriteError(w, err)
		return
	}
	reply, err := d.loop.link.Progress(r.Context(), protocol.ProgressRequest{Epoch: epoch, From: from, ProgressBody: body})
	if err != nil {
		protocol.WriteError(w, d.forwardRefusal(err))
		return
	}
	protocol.WriteJSON(w, http.StatusOK, reply)
}

// registerWorkRoutes adds atc_progress's route.
func (d *daemon) registerWorkRoutes(mux *http.ServeMux) {
	mux.HandleFunc("POST "+localapi.PathProgress, d.localProgress)
}
