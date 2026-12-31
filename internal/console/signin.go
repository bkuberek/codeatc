package console

import (
	"context"
	"html/template"
	"mime"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/store"
)

// maxSignInBody bounds the sign-in request: an owner token is 64 characters.
const maxSignInBody = 4 << 10

// pageCSP is the policy of the pages of this package: no script, no outside resource, forms to this origin only.
// The web UI of a later task serves its own pages with its own policy.
const pageCSP = "default-src 'none'; style-src 'unsafe-inline'; img-src 'self'; font-src 'self'; manifest-src 'self'; form-action 'self'; frame-ancestors 'none'; base-uri 'none'"

// SessionInfo is the answer to a sign-in and to a read of the session.
type SessionInfo struct {
	Login     string `json:"login"`
	ExpiresAt int64  `json:"expires_at"`
}

type signInRequest struct {
	Token string `json:"token"`
}

// postSession signs the owner in: the SHA-256 of the presented owner token is compared with the configured hash
// in constant time, and a match creates a session whose token goes to the browser as a cookie and is stored only
// as its digest. A JSON request is answered with JSON; the form of the sign-in page is answered with a redirect.
// Every token is checked at once and the right one signs in at once; a wrong one is answered after its source's
// delay (refuseSignIn). The route has no request budget, so the work after the check carries one of its own.
func (c *Console) postSession(w http.ResponseWriter, r *http.Request, owner Owner) error {
	ctx, cancel := context.WithTimeout(r.Context(), requestBudget)
	defer cancel()
	token, form, err := readSignIn(w, r.WithContext(ctx))
	if err != nil {
		return err
	}
	if !protocol.DigestEqual(token, c.cfg.OwnerTokenHash) {
		cancel()
		return c.refuseSignIn(w, r, owner, form)
	}
	sessionToken := protocol.NewSecret()
	session, err := c.st.CreateOwnerSession(ctx, protocol.Digest(sessionToken), owner.Login, SessionTTL)
	if err != nil {
		return err
	}
	c.log.Info("owner signed in", "login", owner.Login)
	http.SetCookie(w, c.sessionCookie(r, sessionToken, SessionTTL))
	if form {
		http.Redirect(w, r, "/", http.StatusSeeOther)
		return nil
	}
	protocol.WriteJSON(w, http.StatusOK, SessionInfo{Login: session.Login, ExpiresAt: session.ExpiresAt})
	return nil
}

// refuseSignIn answers a wrong owner token after the delay of its source: 1 second after the source's first
// failure, doubling with each further one up to 30 seconds. While 16 wrong attempts of the source wait, it answers
// 429 too_many_attempts at once, with Retry-After set to the delay, and logs those only as a count once a minute.
func (c *Console) refuseSignIn(w http.ResponseWriter, r *http.Request, owner Owner, form bool) error {
	source := signInSourceOf(r.RemoteAddr)
	delay, admitted := c.signIn.fail(source, c.now())
	if !admitted {
		if n, ok := c.signIn.refusals(c.now()); ok {
			c.log.Warn("sign-in attempts refused while too many wrong tokens wait", "count", n)
		}
		refused := protocol.NewError(protocol.CodeTooManyAttempts, "too many wrong owner tokens wait for their answer: try again later").WaitFor(delay)
		if form {
			w.Header().Set("Retry-After", strconv.Itoa(int((delay+time.Second-1)/time.Second)))
			c.writePage(w, http.StatusTooManyRequests, signInPage, signInData{TooMany: true})
			return nil
		}
		return refused
	}
	defer c.signIn.done(source)
	c.log.Warn("sign-in refused", "login", owner.Login, "delay", delay.String())
	if err := c.opts.signInWait(r.Context(), delay); err != nil {
		return err
	}

	if form {
		c.writePage(w, http.StatusUnauthorized, signInPage, signInData{Failed: true})
		return nil
	}
	return protocol.NewError(protocol.CodeBadCredential, "the owner token was refused")
}

// readSignIn reads the owner token from a JSON body or from the sign-in form, and says which it was.
func readSignIn(w http.ResponseWriter, r *http.Request) (token string, form bool, err error) {
	media, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if media == "application/x-www-form-urlencoded" {
		r.Body = http.MaxBytesReader(w, r.Body, maxSignInBody)
		if err := r.ParseForm(); err != nil {
			return "", true, protocol.Invalid("the form could not be read")
		}
		return strings.TrimSpace(r.PostForm.Get("token")), true, nil
	}
	var body signInRequest
	if err := protocol.DecodeBody(w, r, &body); err != nil {
		return "", false, err
	}
	return strings.TrimSpace(body.Token), false, nil
}

// getSession says who is signed in and until when.
func (c *Console) getSession(w http.ResponseWriter, r *http.Request, owner Owner) error {
	session, err := c.st.TouchOwnerSession(r.Context(), owner.sessionDigest)
	if err != nil {
		return err
	}
	protocol.WriteJSON(w, http.StatusOK, SessionInfo{Login: session.Login, ExpiresAt: session.ExpiresAt})
	return nil
}

// deleteSession signs the owner out: the session is deleted, so the cookie is worth nothing even if it was copied.
func (c *Console) deleteSession(w http.ResponseWriter, r *http.Request, owner Owner) error {
	if err := c.signOut(w, r, owner); err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

// postSignOut is the form of the home page's sign-out button.
func (c *Console) postSignOut(w http.ResponseWriter, r *http.Request, owner Owner) error {
	if err := c.signOut(w, r, owner); err != nil {
		return err
	}
	http.Redirect(w, r, "/sign-in", http.StatusSeeOther)
	return nil
}

func (c *Console) signOut(w http.ResponseWriter, r *http.Request, owner Owner) error {
	c.owners.drop(owner.sessionDigest)
	if err := c.st.DeleteOwnerSession(r.Context(), owner.sessionDigest); err != nil {
		return err
	}
	c.holds.end(owner.sessionDigest)
	http.SetCookie(w, c.sessionCookie(r, "", -1))
	c.log.Info("owner signed out", "login", owner.Login)
	return nil
}

// sessionCookie is the cookie of a session: Secure (whenever the console is served over https), HttpOnly and
// SameSite=Strict, for the lifetime of the session. A negative ttl clears it.
func (c *Console) sessionCookie(r *http.Request, token string, ttl time.Duration) *http.Cookie {
	cookie := &http.Cookie{
		Name: SessionCookie, Value: token, Path: "/", HttpOnly: true, Secure: c.cfg.SecureCookieFor(r),
		SameSite: http.SameSiteStrictMode,
	}
	if ttl < 0 {
		cookie.MaxAge = -1
		return cookie
	}
	cookie.MaxAge = int(ttl / time.Second)
	cookie.Expires = c.now().Add(ttl)
	return cookie
}

// pageSignIn shows the sign-in form, or sends a signed-in owner home.
func (c *Console) pageSignIn(w http.ResponseWriter, r *http.Request, _ Owner) error {
	if _, err := c.authenticateOwner(r, true); err == nil {
		http.Redirect(w, r, "/", http.StatusSeeOther)
		return nil
	}
	c.writePage(w, http.StatusOK, signInPage, signInData{})
	return nil
}

// pageHome is the page the owner lands on. A module that serves the web UI takes it over (Routes.Home), after
// this has sent a browser with no session to the sign-in page. With no such module it shows who is signed in, the
// machines and the live sessions as plain tables, which is enough to see the console work.
func (c *Console) pageHome(w http.ResponseWriter, r *http.Request, _ Owner) error {
	owner, err := c.authenticateOwner(r, true)
	if err != nil {
		if protocol.IsCode(err, protocol.CodeSessionRequired) {
			http.Redirect(w, r, "/sign-in", http.StatusSeeOther)
			return nil
		}
		return err
	}
	if c.home != nil {
		return c.home(w, r, owner)
	}
	machines, err := c.machineViews(r, false)
	if err != nil {
		return err
	}
	sessions, err := c.sessionViews(r, store.SessionFilter{Live: true, Limit: 200})
	if err != nil {
		return err
	}
	c.writePage(w, http.StatusOK, homePage, homeData{Login: owner.Login, Machines: machines, Sessions: sessions})
	return nil
}

func (c *Console) writePage(w http.ResponseWriter, status int, page *template.Template, data any) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Content-Security-Policy", pageCSP)
	w.WriteHeader(status)
	if err := page.Execute(w, data); err != nil {
		c.log.Warn("page not written", "error", err)
	}
}

type signInData struct{ Failed, TooMany bool }

type homeData struct {
	Login    string
	Machines []MachineView
	Sessions []SessionView
}

const pageHead = `<!doctype html>
<html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width, initial-scale=1">
<meta name="color-scheme" content="light dark"><title>CodeATC</title>
<link rel="manifest" href="/ui/brand/manifest.webmanifest">
<link rel="icon" href="/ui/brand/favicon.svg" type="image/svg+xml">
<link rel="icon" href="/ui/brand/favicon-32.png" type="image/png" sizes="32x32">
<link rel="apple-touch-icon" href="/ui/brand/apple-touch-icon.png">
<meta name="theme-color" content="#f4f6fb" media="(prefers-color-scheme: light)">
<meta name="theme-color" content="#070b14" media="(prefers-color-scheme: dark)">
<style>
@font-face{font-family:"Inter Variable";font-display:swap;font-weight:100 900;src:url(/ui/brand/inter.woff2) format("woff2")}
:root{--bg:#f4f6fb;--panel:#fff;--ink:#0b1220;--muted:#4a5874;--line:#c5cddc;--accent:#ffb547;--on-accent:#070b14;--focus:#2f5bd3;--bad:#c42b2b}
@media (prefers-color-scheme:dark){:root{--bg:#070b14;--panel:#111a2c;--ink:#e8edf7;--muted:#8d9bb8;--line:#26344f;--focus:#ffb547;--bad:#ff6b6b}}
body{font:16px/1.5 "Inter Variable",system-ui,-apple-system,"Segoe UI",sans-serif;margin:0 auto;max-width:60rem;padding:16px;background:var(--bg);color:var(--ink)}
h1{font-size:1.4rem}
.lockup{display:flex;align-items:center;justify-content:center;gap:10px;margin:12vh 0 20px}
.lockup img{display:block}
input,button{font:inherit;padding:.65rem .8rem;box-sizing:border-box;border-radius:10px;min-height:44px}
input{width:100%;margin:.35rem 0 1rem;border:1px solid var(--line);background:var(--bg);color:var(--ink)}
:focus-visible{outline:2px solid var(--focus);outline-offset:2px}
button{border:1px solid var(--accent);background:var(--accent);color:var(--on-accent);font-weight:650;cursor:pointer}
form.card{background:var(--panel);border:1px solid var(--line);border-radius:16px;padding:22px;max-width:24rem;margin:0 auto}
form.card button{width:100%}
label{font-size:14px;color:var(--muted)}
table{border-collapse:collapse;width:100%;margin:.5rem 0 1.5rem}
th,td{text-align:left;padding:.25rem .5rem;border-bottom:1px solid var(--line)}
.wrap{overflow-x:auto}.err{color:var(--bad)}.dim{color:var(--muted)}
</style></head><body>`

// lockup is the brand's mark and wordmark, each in the file for the scheme: the logo of the sign-in page.
const lockup = `<div class="lockup"><img src="/ui/brand/favicon.svg" alt="" width="40" height="40">
<picture><source srcset="/ui/brand/wordmark-on-dark.svg" media="(prefers-color-scheme: dark)">
<img src="/ui/brand/wordmark-on-light.svg" alt="CodeATC" width="111" height="28"></picture></div>`

var signInPage = template.Must(template.New("sign-in").Parse(pageHead + lockup + `
<form class="card" method="post" action="/v1/session">
<h1>Sign in</h1>
{{if .Failed}}<p class="err" role="alert">The owner token was refused.</p>{{end}}
{{if .TooMany}}<p class="err" role="alert">Too many wrong tokens are waiting for their answer. Try again in a moment.</p>{{end}}
<label for="token">Owner token</label>
<input id="token" name="token" type="password" autocomplete="off" autocapitalize="off" spellcheck="false" required autofocus>
<button type="submit">Sign in</button>
</form></body></html>`))

var homePage = template.Must(template.New("home").Parse(pageHead + `
<h1>CodeATC</h1>
<p class="dim">Signed in as {{.Login}}.
<form method="post" action="/sign-out" style="display:inline"><button type="submit">Sign out</button></form></p>
<h2>Machines</h2>
<div class="wrap"><table>
<tr><th>Name</th><th>Status</th><th>Live sessions</th><th>atcd</th><th>OS</th></tr>
{{range .Machines}}<tr><td>{{.Name}}</td><td>{{.Status}}</td><td>{{.LiveSessions}}</td><td>{{.LabdVersion}}</td><td>{{.OS}}/{{.Arch}}</td></tr>
{{else}}<tr><td colspan="5" class="dim">No machine has joined yet.</td></tr>{{end}}
</table></div>
<h2>Sessions</h2>
<div class="wrap"><table>
<tr><th>Machine</th><th>Provider</th><th>State</th><th>Title</th><th>Directory</th></tr>
{{range .Sessions}}<tr><td>{{.MachineName}}</td><td>{{.Provider}}</td><td>{{.State}}{{if .Unreachable}} (unreachable){{end}}{{if .Stalled}} (stalled){{end}}</td><td>{{if .Title}}{{.Title}}{{end}}</td><td>{{if .CWD}}{{.CWD}}{{end}}</td></tr>
{{else}}<tr><td colspan="5" class="dim">No live session.</td></tr>{{end}}
</table></div>
</body></html>`))

func waitSignIn(ctx context.Context, delay time.Duration) error {
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}
