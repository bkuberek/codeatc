package protocol

import (
	"net/http"
	"strconv"
	"strings"
)

// The route patterns of the worker protocol, in the form of net/http's ServeMux (method, space, path with
// {name} wildcards). The console registers these and atcd's client calls the paths they stand for, so neither end
// spells a route by hand. The owner routes need an owner session; the machine routes need the machine's Bearer
// credential, and every one after session open carries the epoch.
const (
	// Owner routes: join tokens and revocation.
	PatternCreateJoinToken = "POST " + PathJoinTokens
	PatternRevokeJoinToken = "POST " + PathJoinTokens + "/{id}/revoke"
	PatternRevokeMachine   = "POST /v1/machines/{id}/revoke"

	// Machine routes. Register carries no bearer.
	PatternRegister    = "POST " + PathRegister
	PatternOpenSession = "POST /v1/machines/{id}/sessions"
	PatternHeartbeat   = "POST /v1/machines/{id}/heartbeat"
	PatternDesired     = "GET /v1/machines/{id}/desired"
	PatternWatch       = "GET /v1/machines/{id}/watch"
	PatternUpload      = "POST /v1/machines/{id}/events"
	PatternRelay       = "GET /v1/machines/{id}/relays/{relay_id}"
)

// BearerCredential returns the credential of an `Authorization: Bearer <credential>` header, and false when the
// request carries none in that form.
func BearerCredential(r *http.Request) (string, bool) {
	credential, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	credential = strings.TrimSpace(credential)
	return credential, ok && credential != ""
}

// RequestEpoch returns the epoch of a GET call or a WebSocket upgrade, from the Lab-Epoch header. A missing
// or malformed one is a 400 invalid; a POST carries its epoch in the body instead.
func RequestEpoch(r *http.Request) (int64, error) {
	epoch, err := strconv.ParseInt(r.Header.Get(HeaderEpoch), 10, 64)
	if err != nil || epoch < 1 {
		return 0, Invalid("the %s header is the session's epoch", HeaderEpoch)
	}
	return epoch, nil
}
