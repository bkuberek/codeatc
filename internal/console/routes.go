package console

import (
	"net/http"

	"github.com/bkuberek/codeatc/internal/protocol"
)

// routes registers the routes of the core, in three groups: what atcd calls, what the owner's browser calls
// (the pages, the sign-in and the JSON API), and the one open route that reveals nothing. The modules register
// theirs after these, through Routes.
func (c *Console) routes() {
	c.handleOpen("GET /healthz", c.healthz)

	// What atcd calls. Register carries no bearer; every other route does.
	c.handleOpen(protocol.PatternRegister, c.registerMachine)
	c.handleMachine(protocol.PatternOpenSession, c.openSession, routeConfig{})
	c.handleMachine(protocol.PatternHeartbeat, c.heartbeat, routeConfig{})
	c.handleMachine(protocol.PatternDesired, c.handleDesired, routeConfig{epoch: true})
	c.handleMachine(protocol.PatternWatch, c.watch, routeConfig{epoch: true, streaming: true})
	c.handleMachine(protocol.PatternUpload, c.upload, routeConfig{})

	// Sign-in and the pages of this package. The sign-in routes check the identity and the origin only.
	c.handleOwner("GET /sign-in", c.pageSignIn, false, routeConfig{})
	c.handleOwner("GET /{$}", c.pageHome, false, routeConfig{})
	// A wrong owner token waits up to 30 seconds before its answer, longer than the request budget, so the sign-in
	// bounds its own work instead (postSession).
	c.handleOwner("POST /v1/session", c.postSession, false, routeConfig{streaming: true})
	c.handleOwner("GET /v1/session", c.getSession, true, routeConfig{})
	c.handleOwner("DELETE /v1/session", c.deleteSession, true, routeConfig{})
	c.handleOwner("POST /sign-out", c.postSignOut, true, routeConfig{})

	// The JSON API of the owner.
	c.handleOwner(protocol.PatternCreateJoinToken, c.createJoinToken, true, routeConfig{})
	c.handleOwner("GET "+protocol.PathJoinTokens, c.listJoinTokens, true, routeConfig{})
	c.handleOwner(protocol.PatternRevokeJoinToken, c.revokeJoinToken, true, routeConfig{})
	c.handleOwner("GET /v1/machines", c.listMachines, true, routeConfig{})
	c.handleOwner("GET /v1/machines/{id}", c.getMachine, true, routeConfig{})
	c.handleOwner(protocol.PatternRevokeMachine, c.revokeMachine, true, routeConfig{})
	c.handleOwner("PUT /v1/machines/{id}/worktree-root", c.putWorktreeRoot, true, routeConfig{})
	c.handleOwner("PUT /v1/machines/{id}/worker-cap", c.putWorkerCap, true, routeConfig{})
	c.handleOwner("GET /v1/settings", c.getSettings, true, routeConfig{})
	c.handleOwner("PATCH /v1/settings", c.patchSettings, true, routeConfig{})
	c.handleOwner("GET /v1/sessions", c.listSessions, true, routeConfig{})
	c.handleOwner("GET /v1/sessions/{lane_id}", c.getSessionDetail, true, routeConfig{})
	c.handleOwner("GET /v1/events", c.listEvents, true, routeConfig{})
	c.handleOwner("GET /v1/events/stream", c.streamEvents, true, routeConfig{streaming: true})
}

// healthz answers 200 while the database answers and 503 for any Ping error, whatever it is, so that a
// supervisor can tell a console that runs from one that can serve. It reveals nothing (the error is logged, not
// returned) and takes no credential; the Host check still applies.
func (c *Console) healthz(w http.ResponseWriter, r *http.Request) error {
	if err := c.st.Ping(r.Context()); err != nil {
		c.log.Error("healthz: the database did not answer", "error", err)
		return protocol.NewError(protocol.CodeUnavailable, "the database could not answer").WaitFor(unavailableWait)
	}
	protocol.WriteJSON(w, http.StatusOK, map[string]string{"status": "ok"})
	return nil
}
