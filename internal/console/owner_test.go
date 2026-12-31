package console_test

import (
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/bkuberek/codeatc/internal/console"
	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/store"
)

// The browser's routes answer the owner only: the identity header tailscale serve adds must be the configured
// login, compared without case and without the whitespace around it.
func TestBrowserRoutesNeedTheOwnersIdentity(t *testing.T) {
	h := newHarness(t)
	owner := h.owner()
	tests := []struct {
		name   string
		mutate func(*http.Request)
		want   int
	}{
		{"as sent by the browser helper: other case, spaces around", func(*http.Request) {}, http.StatusOK},
		{"exactly the configured login", func(r *http.Request) { r.Header.Set(console.HeaderTailscaleLogin, ownerLogin) }, http.StatusOK},
		{"no header", func(r *http.Request) { r.Header.Del(console.HeaderTailscaleLogin) }, http.StatusForbidden},
		{"another login", func(r *http.Request) { r.Header.Set(console.HeaderTailscaleLogin, "someone@example.com") }, http.StatusForbidden},
		{"a prefix of the login", func(r *http.Request) { r.Header.Set(console.HeaderTailscaleLogin, "owner@example.co") }, http.StatusForbidden},
		{"the login and a second header", func(r *http.Request) { r.Header.Add(console.HeaderTailscaleLogin, "someone@example.com") }, http.StatusForbidden},
		{"an empty header", func(r *http.Request) { r.Header.Set(console.HeaderTailscaleLogin, "") }, http.StatusForbidden},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := owner.send(http.MethodGet, "/v1/machines", nil, tt.mutate)
			if r.StatusCode != tt.want {
				t.Errorf("status = %d, want %d: %s", r.StatusCode, tt.want, r.Body)
			}
			if tt.want == http.StatusForbidden && r.code() != protocol.CodeForbidden {
				t.Errorf("code = %q", r.code())
			}
		})
	}

	// The pages and the sign-in carry the same gate, before anything else is looked at.
	for _, path := range []string{"/", "/sign-in"} {
		r := h.browser().send(http.MethodGet, path, nil, func(r *http.Request) { r.Header.Del(console.HeaderTailscaleLogin) })
		if r.StatusCode != http.StatusForbidden {
			t.Errorf("GET %s with no identity = %d", path, r.StatusCode)
		}
	}
	r := h.browser().send(http.MethodPost, "/v1/session", map[string]string{"token": ownerToken}, func(r *http.Request) { r.Header.Del(console.HeaderTailscaleLogin) })
	if r.StatusCode != http.StatusForbidden || len(r.Cookies()) != 0 {
		t.Errorf("sign-in with no identity = %d, cookies %v", r.StatusCode, r.Cookies())
	}
}

// Signing in: SHA-256 of the owner token against the configured hash, then a session cookie that is Secure,
// HttpOnly and SameSite=Strict for 12 hours. The store holds the digest of the session token, never the token.
func TestSigningInWithTheOwnerToken(t *testing.T) {
	h := newHarness(t)
	b := h.browser()

	for _, token := range []string{"", "wrong", strings.Repeat("ab", 31), strings.ToUpper(ownerToken) + "0", protocol.Digest(ownerToken)} {
		r := b.send(http.MethodPost, "/v1/session", map[string]string{"token": token})
		if r.StatusCode != http.StatusUnauthorized || r.code() != protocol.CodeBadCredential || len(r.Cookies()) != 0 {
			t.Errorf("token %q: %d %s, cookies %v", token, r.StatusCode, r.Body, r.Cookies())
		}
	}
	if r := b.get("/v1/session"); r.StatusCode != http.StatusUnauthorized || r.code() != protocol.CodeSessionRequired {
		t.Errorf("session before sign-in = %d %s", r.StatusCode, r.Body)
	}

	r := b.send(http.MethodPost, "/v1/session", map[string]string{"token": "  " + ownerToken + "\n"})
	if r.StatusCode != http.StatusOK {
		t.Fatalf("sign-in = %d %s", r.StatusCode, r.Body)
	}
	var cookie *http.Cookie
	for _, c := range r.Cookies() {
		if c.Name == console.SessionCookie {
			cookie = c
		}
	}
	if cookie == nil || !cookie.HttpOnly || !cookie.Secure || cookie.SameSite != http.SameSiteStrictMode || cookie.Path != "/" ||
		cookie.MaxAge != 12*3600 || !protocol.ValidSecret(cookie.Value) {
		t.Fatalf("cookie = %+v", cookie)
	}
	var info console.SessionInfo
	r.json(t, &info)
	if info.Login != ownerLogin || info.ExpiresAt != h.nowMs()+12*3600*1000 {
		t.Errorf("session = %+v", info)
	}
	if _, err := h.st.TouchOwnerSession(h.ctx(), cookie.Value); err == nil {
		t.Error("the store knows the session by its token, not by its digest")
	}
	stored, err := h.st.TouchOwnerSession(h.ctx(), protocol.Digest(cookie.Value))
	if err != nil || stored.Login != ownerLogin {
		t.Errorf("stored session = %+v, %v", stored, err)
	}

	b.cookie = cookie
	who := b.get("/v1/session")
	if who.StatusCode != http.StatusOK {
		t.Errorf("whoami = %d %s", who.StatusCode, who.Body)
	}
	if strings.Contains(h.log.String(), ownerToken) || strings.Contains(h.log.String(), cookie.Value) {
		t.Error("the log holds the owner token or a session token")
	}
}

func TestASessionLastsTwelveHoursAndEndsWithSignOut(t *testing.T) {
	h := newHarness(t)
	b := h.owner()
	h.clock.Advance(12*time.Hour - time.Second)
	if r := b.get("/v1/machines"); r.StatusCode != http.StatusOK {
		t.Fatalf("a session of 11h59m = %d", r.StatusCode)
	}
	h.clock.Advance(2 * time.Second)
	if r := b.get("/v1/machines"); r.StatusCode != http.StatusUnauthorized || r.code() != protocol.CodeSessionRequired {
		t.Errorf("an expired session = %d %s", r.StatusCode, r.Body)
	}

	b = h.owner()
	copied := *b.cookie
	r := b.send(http.MethodDelete, "/v1/session", nil)
	if r.StatusCode != http.StatusNoContent {
		t.Fatalf("sign-out = %d %s", r.StatusCode, r.Body)
	}
	cleared := false
	for _, c := range r.Cookies() {
		cleared = cleared || (c.Name == console.SessionCookie && c.MaxAge < 0)
	}
	if !cleared {
		t.Error("sign-out did not clear the cookie")
	}
	// A copy of the cookie is worth nothing once the session is deleted.
	stolen := h.browser()
	stolen.cookie = &copied
	if r := stolen.get("/v1/machines"); r.StatusCode != http.StatusUnauthorized {
		t.Errorf("a signed-out session = %d", r.StatusCode)
	}
}

func TestACookieIsNotEnoughWithoutTheSameIdentityOrWithJunk(t *testing.T) {
	h := newHarness(t)
	token := protocol.NewSecret()
	if _, err := h.st.CreateOwnerSession(h.ctx(), protocol.Digest(token), "other@example.com", console.SessionTTL); err != nil {
		t.Fatal(err)
	}
	b := h.browser()
	b.cookie = &http.Cookie{Name: console.SessionCookie, Value: token}
	if r := b.get("/v1/machines"); r.StatusCode != http.StatusUnauthorized || r.code() != protocol.CodeSessionRequired {
		t.Errorf("a session of another login = %d %s", r.StatusCode, r.Body)
	}
	for _, value := range []string{"", "short", strings.Repeat("A", 43), protocol.NewSecret()} {
		b.cookie = &http.Cookie{Name: console.SessionCookie, Value: value}
		if r := b.get("/v1/machines"); r.StatusCode != http.StatusUnauthorized {
			t.Errorf("cookie %q = %d", value, r.StatusCode)
		}
	}
	// A daemon's credential opens nothing of the owner's.
	d := h.joined("beta")
	viaBearer := h.browser()
	if r := viaBearer.send(http.MethodGet, "/v1/machines", nil, func(r *http.Request) { r.Header.Set("Authorization", "Bearer "+d.credential) }); r.StatusCode != http.StatusUnauthorized {
		t.Errorf("a bearer credential on an owner route = %d", r.StatusCode)
	}
	noIdentity := h.browser()
	if r := noIdentity.send(http.MethodGet, "/v1/machines", nil, func(r *http.Request) {
		r.Header.Del(console.HeaderTailscaleLogin)
		r.Header.Set("Authorization", "Bearer "+d.credential)
	}); r.StatusCode != http.StatusForbidden {
		t.Errorf("a bearer credential with no identity on an owner route = %d", r.StatusCode)
	}
}

// Every state-changing request and every WebSocket upgrade must come from the console's own origin.
func TestStateChangingRequestsAndUpgradesCheckTheOrigin(t *testing.T) {
	h := newHarness(t)
	b := h.owner()
	withOrigin := func(origin string) func(*http.Request) {
		return func(r *http.Request) {
			if origin == "-" {
				r.Header.Del("Origin")
				return
			}
			r.Header.Set("Origin", origin)
		}
	}
	tests := []struct {
		name, origin string
		want         int
	}{
		{"the console's origin", "https://console.example.ts.net", http.StatusCreated},
		{"with the default port spelled out", "https://console.example.ts.net:443", http.StatusCreated},
		{"in another case", "https://CONSOLE.example.ts.net", http.StatusCreated},
		{"no origin", "-", http.StatusForbidden},
		{"null", "null", http.StatusForbidden},
		{"another site", "https://evil.example", http.StatusForbidden},
		{"a sibling name", "https://console.example.ts.net.evil.example", http.StatusForbidden},
		{"another scheme", "http://console.example.ts.net", http.StatusForbidden},
		{"another port", "https://console.example.ts.net:8443", http.StatusForbidden},
		{"with a path", "https://console.example.ts.net/x", http.StatusForbidden},
		{"with credentials", "https://user@console.example.ts.net", http.StatusForbidden},
		{"not a URL", "console.example.ts.net", http.StatusForbidden},
	}
	for i, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			body := protocol.CreateJoinToken{MachineName: "m" + strings.Repeat("x", i%5) + "n" + string(rune('a'+i))}
			r := b.send(http.MethodPost, protocol.PathJoinTokens, body, withOrigin(tt.origin))
			if r.StatusCode != tt.want {
				t.Errorf("status = %d, want %d: %s", r.StatusCode, tt.want, r.Body)
			}
			if tt.want == http.StatusForbidden && r.code() != protocol.CodeForbidden {
				t.Errorf("code = %q", r.code())
			}
		})
	}
	if got := h.countEvents("join_grant.created"); got != 3 {
		t.Errorf("a refused request changed state: %d grants", got)
	}

	// Every method that is not a read, including sign-in itself and sign-out.
	for _, call := range []struct{ method, path string }{
		{http.MethodPost, "/v1/session"}, {http.MethodDelete, "/v1/session"}, {http.MethodPost, "/sign-out"},
		{http.MethodPost, "/v1/machines/" + protocol.NewULID() + "/revoke"},
	} {
		r := b.send(call.method, call.path, map[string]string{"token": ownerToken}, withOrigin("-"))
		if r.StatusCode != http.StatusForbidden {
			t.Errorf("%s %s with no origin = %d", call.method, call.path, r.StatusCode)
		}
	}

	// A read needs no origin, and a WebSocket upgrade, which is a read a page can open across sites, does.
	if r := b.send(http.MethodGet, "/v1/machines", nil, withOrigin("-")); r.StatusCode != http.StatusOK {
		t.Errorf("a read with no origin = %d", r.StatusCode)
	}
	upgrade := func(origin string) func(*http.Request) {
		return func(r *http.Request) {
			r.Header.Set("Connection", "Upgrade")
			r.Header.Set("Upgrade", "websocket")
			withOrigin(origin)(r)
		}
	}
	if r := b.send(http.MethodGet, "/v1/machines", nil, upgrade("-")); r.StatusCode != http.StatusForbidden {
		t.Errorf("an upgrade with no origin = %d", r.StatusCode)
	}
	if r := b.send(http.MethodGet, "/v1/machines", nil, upgrade("https://evil.example")); r.StatusCode != http.StatusForbidden {
		t.Errorf("an upgrade from another site = %d", r.StatusCode)
	}
	if r := b.send(http.MethodGet, "/v1/machines", nil, upgrade("https://console.example.ts.net")); r.StatusCode != http.StatusOK {
		t.Errorf("an upgrade from the console's page = %d", r.StatusCode)
	}
}

// The daemons' routes ask for neither the identity header nor an origin: atcd on a tagged machine has none.
func TestDaemonRoutesNeedNoIdentityOrOrigin(t *testing.T) {
	h := newHarness(t)
	d := h.joined("beta")
	req, _ := http.NewRequestWithContext(h.ctx(), http.MethodGet, h.srv.URL+protocol.MachinePath(d.machineID, "desired")+"?since=0", nil)
	req.Header.Set("Authorization", "Bearer "+d.credential)
	req.Header.Set(protocol.HeaderEpoch, "1")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Errorf("desired state with a credential only = %d", resp.StatusCode)
	}
}

func TestTheSignInPageAndTheFormFlow(t *testing.T) {
	h := newHarness(t)
	b := h.browser()

	page := b.get("/sign-in")
	if page.StatusCode != http.StatusOK || !strings.Contains(page.Header.Get("Content-Type"), "text/html") ||
		!strings.Contains(string(page.Body), `type="password"`) || !strings.Contains(string(page.Body), `action="/v1/session"`) {
		t.Fatalf("sign-in page = %d %s", page.StatusCode, page.Body)
	}
	if csp := page.Header.Get("Content-Security-Policy"); !strings.Contains(csp, "default-src 'none'") || strings.Contains(csp, "script-src") {
		t.Errorf("policy = %q", csp)
	}
	if page.Header.Get("Cache-Control") != "no-store" || page.Header.Get("X-Content-Type-Options") != "nosniff" {
		t.Errorf("headers = %v", page.Header)
	}
	// Under no-referrer a browser posts the form with "Origin: null", which the Origin check refuses.
	if policy := page.Header.Get("Referrer-Policy"); policy != "same-origin" {
		t.Errorf("Referrer-Policy = %q: the form's POST must carry the console's origin", policy)
	}
	if home := b.get("/"); home.StatusCode != http.StatusSeeOther || home.Header.Get("Location") != "/sign-in" {
		t.Errorf("home before sign-in = %d -> %q", home.StatusCode, home.Header.Get("Location"))
	}

	wrong := b.send(http.MethodPost, "/v1/session", url.Values{"token": {"nope"}}.Encode())
	if wrong.StatusCode != http.StatusUnauthorized || !strings.Contains(string(wrong.Body), "The owner token was refused") || len(wrong.Cookies()) != 0 {
		t.Errorf("a wrong token in the form = %d %s", wrong.StatusCode, wrong.Body)
	}
	right := b.send(http.MethodPost, "/v1/session", url.Values{"token": {ownerToken}}.Encode())
	if right.StatusCode != http.StatusSeeOther || right.Header.Get("Location") != "/" || len(right.Cookies()) != 1 {
		t.Fatalf("the form = %d -> %q, cookies %v", right.StatusCode, right.Header.Get("Location"), right.Cookies())
	}
	b.cookie = right.Cookies()[0]
	if again := b.get("/sign-in"); again.StatusCode != http.StatusSeeOther || again.Header.Get("Location") != "/" {
		t.Errorf("sign-in page when signed in = %d", again.StatusCode)
	}

	d := h.joined("beta")
	row := h.row(100)
	row.Title = `<script>alert("x")</script>`
	d.mustBeat(report(), []protocol.SessionRow{row})
	home := b.get("/")
	if home.StatusCode != http.StatusOK || !strings.Contains(string(home.Body), "beta") || !strings.Contains(string(home.Body), "reachable") ||
		!strings.Contains(string(home.Body), "owner@example.com") {
		t.Errorf("home = %d %s", home.StatusCode, home.Body)
	}
	if strings.Contains(string(home.Body), "<script>") || !strings.Contains(string(home.Body), "&lt;script&gt;") {
		t.Errorf("a session title reached the page unescaped: %s", home.Body)
	}

	out := b.send(http.MethodPost, "/sign-out", "")
	if out.StatusCode != http.StatusSeeOther || out.Header.Get("Location") != "/sign-in" {
		t.Errorf("sign-out = %d -> %q", out.StatusCode, out.Header.Get("Location"))
	}
	if r := b.get("/v1/machines"); r.StatusCode != http.StatusUnauthorized {
		t.Errorf("after the form sign-out = %d", r.StatusCode)
	}
}

func TestHealthzAnswersWithoutCredentials(t *testing.T) {
	h := newHarness(t)
	resp, err := http.Get(h.srv.URL + "/healthz")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Errorf("healthz = %d", resp.StatusCode)
	}
	resp, err = http.Get(h.srv.URL + "/v1/nothing-here")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusNotFound || resp.Header.Get("Content-Type") != protocol.MediaJSON {
		t.Errorf("unknown route = %d %s", resp.StatusCode, resp.Header.Get("Content-Type"))
	}
}

// The machine view and the session view derive what the console does not store: reachability from the
// heartbeat, freshness, stalled.
func TestTheOwnerAPIShowsMachinesSessionsAndEvents(t *testing.T) {
	h := newHarness(t)
	o := h.owner()
	beta, alpha := h.joined("beta"), h.joined("alpha")
	rep := report()
	rep.Warnings = []string{protocol.WarnOTLPUnavailable}
	beta.mustBeat(rep, []protocol.SessionRow{h.row(100), h.row(101)})
	alpha.mustBeat(report(), []protocol.SessionRow{func() protocol.SessionRow { r := h.row(200); r.Provider = "codex"; return r }()})

	var machines struct {
		Machines []console.MachineView `json:"machines"`
	}
	o.get("/v1/machines").json(t, &machines)
	if len(machines.Machines) != 2 {
		t.Fatalf("machines = %+v", machines.Machines)
	}
	byName := map[string]console.MachineView{}
	for _, m := range machines.Machines {
		byName[m.Name] = m
	}
	mv := byName["beta"]
	if mv.Status != console.StatusReachable || !mv.Reachable || mv.LiveSessions != 2 || mv.Epoch != 1 || mv.OS != "linux" || mv.LabdVersion != "0.1.0" ||
		len(mv.Warnings) != 1 || mv.Warnings[0] != protocol.WarnOTLPUnavailable || !mv.CapacityAvailable || mv.Report == nil || mv.Manifest == nil || mv.LastBeatAt == nil {
		t.Errorf("beta = %+v", mv)
	}
	var detail console.MachineView
	o.get("/v1/machines/"+mv.ID).json(t, &detail)
	if detail.ID != mv.ID || detail.LiveSessions != 2 {
		t.Errorf("machine detail = %+v", detail)
	}
	if r := o.get("/v1/machines/" + protocol.NewULID()); r.StatusCode != http.StatusNotFound {
		t.Errorf("unknown machine = %d", r.StatusCode)
	}
	if strings.Contains(string(o.get("/v1/machines").Body), "credential") {
		t.Error("the machine view shows credential material")
	}

	var all, codex struct {
		Sessions []console.SessionView `json:"sessions"`
	}
	o.get("/v1/sessions").json(t, &all)
	o.get("/v1/sessions?provider=codex").json(t, &codex)
	if len(all.Sessions) != 3 || len(codex.Sessions) != 1 || codex.Sessions[0].MachineName != "alpha" {
		t.Fatalf("sessions: %d all, %d codex", len(all.Sessions), len(codex.Sessions))
	}
	sv := all.Sessions[0]
	if sv.Freshness != console.FreshnessObserved || sv.Unreachable || sv.Stalled || sv.State != "idle" || sv.Warnings == nil || sv.Messaging == nil {
		t.Errorf("session = %+v", sv)
	}
	var one struct {
		Session     console.SessionView      `json:"session"`
		Generations []console.GenerationView `json:"generations"`
	}
	o.get("/v1/sessions/"+sv.LaneID).json(t, &one)
	if one.Session.LaneID != sv.LaneID || len(one.Generations) != 1 || one.Generations[0].StartReason != "discovered" {
		t.Errorf("session detail = %+v", one)
	}
	for _, path := range []string{"/v1/sessions?limit=x", "/v1/sessions?since=-1", "/v1/events?after=zzz"} {
		if r := o.get(path); r.StatusCode != http.StatusBadRequest {
			t.Errorf("GET %s = %d", path, r.StatusCode)
		}
	}

	// A working session with no activity for 15 minutes is flagged stalled, and a machine whose heartbeat is
	// stale makes its live sessions unreachable, last reported.
	working := h.row(100)
	h.clock.Advance(time.Minute)
	for _, s := range all.Sessions {
		if s.MachineName == "beta" && *s.PID == 100 {
			working.LaneID = protocol.NullString(s.LaneID)
		}
	}
	working.State, working.StateAt, working.LastActivityAt = protocol.StateWorking, h.nowMs(), h.nowMs()
	beta.mustBeat(nil, []protocol.SessionRow{working, h.row(101)})
	h.clock.Advance(stalledPlusOne)
	beta.mustBeat(nil, nil)
	o.get("/v1/sessions?machine="+mv.ID).json(t, &all)
	stalled := 0
	for _, s := range all.Sessions {
		if s.Stalled {
			stalled++
		}
	}
	if stalled != 1 {
		t.Errorf("%d stalled sessions", stalled)
	}

	var events struct {
		Events []protocol.EventRecord `json:"events"`
		Next   int64                  `json:"next"`
		Latest int64                  `json:"latest"`
	}
	o.get("/v1/events?limit=3").json(t, &events)
	if len(events.Events) != 3 || events.Next != events.Events[2].Rev || events.Latest <= events.Next || events.Events[0].Actor.Kind == "" || events.Events[0].Data == nil {
		t.Errorf("events = %+v", events)
	}
	o.get("/v1/events?type=machine.registered").json(t, &events)
	if len(events.Events) != 2 || events.Events[0].Subject.Kind != "machine" {
		t.Errorf("events of a type = %+v", events.Events)
	}
	o.get("/v1/events?subject_kind=machine&subject_id="+mv.ID+"&after=0").json(t, &events)
	if len(events.Events) < 3 {
		t.Errorf("events of a subject = %+v", events.Events)
	}
}

// stalledPlusOne is a little over the 15 minutes after which a working session is flagged.
const stalledPlusOne = console.StalledAfter + time.Minute

func TestAMachineGoesUnreachableWhenItsHeartbeatIsStaleAndReachableAgain(t *testing.T) {
	h := newHarness(t)
	o := h.owner()
	d := h.joined("beta")
	d.mustBeat(report(), []protocol.SessionRow{h.row(100)})
	status := func() (console.MachineView, console.SessionView) {
		var machines struct {
			Machines []console.MachineView `json:"machines"`
		}
		var sessions struct {
			Sessions []console.SessionView `json:"sessions"`
		}
		o.get("/v1/machines").json(t, &machines)
		o.get("/v1/sessions").json(t, &sessions)
		return machines.Machines[0], sessions.Sessions[0]
	}

	h.clock.Advance(10 * time.Second)
	rep := report()
	rep.Warnings = []string{protocol.WarnOTLPUnavailable}
	d.mustBeat(rep, nil)
	h.clock.Advance(protocol.MachineStaleAfter - time.Second)
	if err := h.con.Sweep(h.ctx()); err != nil {
		t.Fatal(err)
	}
	if m, s := status(); m.Status != console.StatusReachable || s.Unreachable || *m.LastBeatAt != h.nowMs()-29000 ||
		*m.ReportedAt != *m.LastBeatAt-rep.AgeMs || len(m.Warnings) != 1 || m.Warnings[0] != protocol.WarnOTLPUnavailable {
		t.Fatal("owner views did not reflect the in-memory heartbeat")
	}
	h.clock.Advance(2 * time.Second)
	if err := h.con.Sweep(h.ctx()); err != nil {
		t.Fatal(err)
	}
	m, s := status()
	if m.Status != console.StatusUnreachable || m.Reachable || s.Freshness != console.FreshnessLastReported || !s.Unreachable || s.State != "idle" {
		t.Errorf("31 seconds after: machine %s, session %+v", m.Status, s)
	}
	if h.countEvents("machine.unreachable") != 1 {
		t.Errorf("events = %v", h.eventTypes())
	}
	if err := h.con.Sweep(h.ctx()); err != nil || h.countEvents("machine.unreachable") != 1 {
		t.Errorf("a second sweep wrote another event: %v", err)
	}

	d.mustBeat(nil, nil)
	m, s = status()
	if m.Status != console.StatusReachable || s.Unreachable || s.Freshness != console.FreshnessObserved || h.countEvents("machine.reachable") != 2 {
		t.Errorf("after the next heartbeat: machine %s, session %+v, %d reachable events", m.Status, s, h.countEvents("machine.reachable"))
	}
}

// Revoking a machine is final for its credential: every later call fails, its live sessions end as
// machine_revoked, and the revocation is in the log.
func TestRevokingAMachine(t *testing.T) {
	h := newHarness(t)
	o := h.owner()
	d := h.joined("beta")
	lane := d.mustBeat(report(), []protocol.SessionRow{h.row(100)}).Lanes[0].LaneID

	r := o.post("/v1/machines/"+d.machineID+"/revoke", nil)
	var got protocol.IDResponse
	r.json(t, &got)
	if r.StatusCode != http.StatusOK || got.ID != d.machineID {
		t.Fatalf("revoke = %d %s", r.StatusCode, r.Body)
	}
	if again := o.post("/v1/machines/"+d.machineID+"/revoke", nil); again.StatusCode != http.StatusOK {
		t.Errorf("revoking twice = %d", again.StatusCode)
	}
	if missing := o.post("/v1/machines/"+protocol.NewULID()+"/revoke", nil); missing.StatusCode != http.StatusNotFound {
		t.Errorf("revoking an unknown machine = %d", missing.StatusCode)
	}

	_, err := d.beat(0, nil, nil)
	refused := refusedWith(t, err, protocol.CodeBadCredential)
	if refused.Status != http.StatusUnauthorized {
		t.Errorf("status = %d", refused.Status)
	}
	if _, err := d.client.Desired(h.ctx(), d.epoch, 0); protocol.CodeOf(err) != protocol.CodeBadCredential {
		t.Errorf("desired state after revocation = %v", err)
	}
	if _, err := d.client.Watch(h.ctx(), d.epoch, 0); protocol.CodeOf(err) != protocol.CodeBadCredential {
		t.Errorf("watch after revocation = %v", err)
	}
	if s, _ := h.st.GetSession(h.ctx(), lane); s.State != store.StateEnded || *s.EndReason != store.EndMachineRevoked {
		t.Errorf("session after revocation = %s %v", s.State, s.EndReason)
	}
	if h.countEvents("machine.revoked") != 1 {
		t.Errorf("events = %v", h.eventTypes())
	}
	var machines struct {
		Machines []console.MachineView `json:"machines"`
	}
	o.get("/v1/machines").json(t, &machines)
	if len(machines.Machines) != 0 {
		t.Errorf("a revoked machine is listed by default: %+v", machines.Machines)
	}
	o.get("/v1/machines?include_revoked=1").json(t, &machines)
	if len(machines.Machines) != 1 || machines.Machines[0].Status != console.StatusRevoked || machines.Machines[0].RevokedAt == nil {
		t.Errorf("revoked machines = %+v", machines.Machines)
	}
	// The machine joins again with a new token, after the owner makes one.
	again := h.register("beta", h.joinToken(o, "beta"))
	if again.machineID == d.machineID {
		t.Error("the new machine has the old ID")
	}
}

// A database that does not answer is 503 whatever its error says: a closed pool, a bad path or a refused
// credential are not in the store's list of unavailable errors, and a supervisor still has to see them.
func TestHealthzAnswers503ForAnyDatabaseFailure(t *testing.T) {
	h := newHarness(t)
	h.st.Close()
	resp, err := http.Get(h.srv.URL + "/healthz")
	if err != nil {
		t.Fatal(err)
	}
	body, err := io.ReadAll(resp.Body)
	resp.Body.Close()
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != http.StatusServiceUnavailable || resp.Header.Get("Content-Type") != protocol.MediaJSON {
		t.Fatalf("healthz = %d %s %s", resp.StatusCode, resp.Header.Get("Content-Type"), body)
	}
	var got struct {
		Error struct{ Code, Message string }
	}
	if err := json.Unmarshal(body, &got); err != nil || got.Error.Code != protocol.CodeUnavailable {
		t.Errorf("envelope = %s (%v)", body, err)
	}
	if strings.Contains(strings.ToLower(string(body)), "closed") || strings.Contains(string(body), "sql:") {
		t.Errorf("the answer carries the error text: %s", body)
	}
	if resp.Header.Get("Retry-After") == "" {
		t.Error("no Retry-After")
	}
	if !strings.Contains(h.log.String(), "healthz") {
		t.Errorf("the failure was not logged: %s", h.log.String())
	}
}
