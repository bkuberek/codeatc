package console

import (
	"context"
	"errors"
	"net/http"
	"strings"

	"github.com/bkuberek/codeatc/internal/console/access"
	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/store"
)

// HeaderTailscaleLogin is the header tailscale serve adds with the login name of the caller (security.md), which
// the tailscale access provider reads.
const HeaderTailscaleLogin = access.HeaderTailscaleLogin

// authenticateMachine is the gate of a daemon's route: the Bearer credential must be the one of the machine the
// route names. A credential is bound to its machine, so it opens no other machine's route. The identity header is
// not looked at: a daemon on a tagged machine carries none. With epoch set, the Lab-Epoch header must be the
// machine's current epoch.
func (c *Console) authenticateMachine(r *http.Request, epoch bool) (store.Machine, error) {
	credential, ok := protocol.BearerCredential(r)
	if !ok || !protocol.ValidSecret(credential) {
		return store.Machine{}, protocol.NewError(protocol.CodeBadCredential, "the request carries no machine credential")
	}
	m, err := c.st.AuthenticateMachine(r.Context(), protocol.Digest(credential))
	if err != nil {
		return store.Machine{}, err
	}
	if m.ID != r.PathValue("id") {
		return store.Machine{}, protocol.NewError(protocol.CodeBadCredential, "the machine credential is not this machine's")
	}
	if epoch {
		got, err := protocol.RequestEpoch(r)
		if err != nil {
			return store.Machine{}, err
		}
		if got != m.Epoch {
			return store.Machine{}, store.ErrStaleEpoch
		}
	}
	return m, nil
}

// authenticateOwner is the gate of a browser route, in this order: the access provider gives the request the
// owner's identity; when it changes state or upgrades to a WebSocket, it comes from the console's own origin; and,
// unless the route is a sign-in route, it carries a live session cookie of that same login.
func (c *Console) authenticateOwner(r *http.Request, needSession bool) (Owner, error) {
	login, err := c.identity(r)
	if err != nil {
		return Owner{}, err
	}
	if changesState(r) {
		if err := c.checkOrigin(r); err != nil {
			return Owner{}, err
		}
	}
	owner := Owner{Login: login}
	if !needSession {
		return owner, nil
	}
	digest, err := c.sessionDigest(r)
	if err != nil {
		return Owner{}, err
	}
	session, err := c.ownerSession(r.Context(), digest)
	if errors.Is(err, store.ErrNotFound) {
		return Owner{}, sessionRequired()
	}
	if err != nil {
		return Owner{}, err
	}
	if !sameLogin(session.Login, login) {
		return Owner{}, sessionRequired()
	}
	owner.sessionDigest, owner.sessionExpiresAt = digest, session.ExpiresAt
	return owner, nil
}

// ownerSession returns the live session for a token digest: from the cache when the console checked it less
// than OwnerCacheFor ago, else from the store, which stamps it at most once a minute.
func (c *Console) ownerSession(ctx context.Context, digest string) (store.OwnerSession, error) {
	now := c.now()
	if s, ok := c.owners.get(digest, now); ok {
		return s, nil
	}
	s, err := c.st.TouchOwnerSession(ctx, digest)
	if err != nil {
		return store.OwnerSession{}, err
	}
	c.owners.put(digest, s, now)
	return s, nil
}

// sessionRequired is the refusal of a request with no live session.
func sessionRequired() error {
	return protocol.NewError(protocol.CodeSessionRequired, "sign in with the owner token first")
}

// identity is the owner's login that the access provider gives a browser request, or its 403 refusal.
func (c *Console) identity(r *http.Request) (string, error) { return c.access.Identity(r) }

// admit is the access provider's gate of every request, on every route, before anything else of it is read: under
// local access the Host check. A refusal is answered 403 forbidden and logged like any request.
func (c *Console) admit(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := c.access.Admit(r); err != nil {
			c.fail(w, r, err)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func sameLogin(a, b string) bool { return access.SameLogin(a, b) }

// changesState says whether a request needs the origin check: every method that is not a read, and every
// WebSocket upgrade, which is a GET a page can open across origins.
func changesState(r *http.Request) bool {
	switch r.Method {
	case http.MethodGet, http.MethodHead, http.MethodOptions:
		return strings.EqualFold(r.Header.Get("Upgrade"), "websocket")
	}
	return true
}

// checkOrigin compares the Origin header with the console's exact origin: the base URL's, or, with none configured,
// the origin the request was sent to (Config.OriginFor), which a page of another site cannot send. A request with no Origin, or with
// the opaque "null", is refused: a browser always sends one with a POST and with a WebSocket upgrade.
func (c *Console) checkOrigin(r *http.Request) error {
	values := r.Header.Values("Origin")
	if len(values) == 1 {
		if got, ok := canonicalOrigin(values[0]); ok && got != "" && got == c.cfg.OriginFor(r) {
			return nil
		}
	}
	return protocol.NewError(protocol.CodeForbidden, "the request does not come from the console's own page")
}

// sessionDigest reads the session cookie and returns the digest the session is stored under.
func (c *Console) sessionDigest(r *http.Request) (string, error) {
	cookie, err := r.Cookie(SessionCookie)
	if err != nil || !protocol.ValidSecret(cookie.Value) {
		return "", sessionRequired()
	}
	return protocol.Digest(cookie.Value), nil
}
