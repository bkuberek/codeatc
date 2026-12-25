package integration

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/bkuberek/codeatc/internal/console"
	"github.com/bkuberek/codeatc/internal/console/coordinators"
	"github.com/bkuberek/codeatc/internal/console/messaging"
	"github.com/bkuberek/codeatc/internal/console/metrics"
	"github.com/bkuberek/codeatc/internal/console/requests"
	"github.com/bkuberek/codeatc/internal/console/terminal"
	"github.com/bkuberek/codeatc/internal/console/work"
	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/store"
	"github.com/bkuberek/codeatc/internal/store/storetest"
)

const (
	ownerLogin = "owner@example.com"
	// wait is how long a test waits for something the daemons do on their own.
	wait = 20 * time.Second
)

// ownerToken is the token the owner types; the console only holds its hash.
var ownerToken = strings.Repeat("ab", 32)

// syncBuffer is a log destination that several goroutines write to.
type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

func debugLogger(w io.Writer) *slog.Logger {
	return slog.New(slog.NewTextHandler(w, &slog.HandlerOptions{Level: slog.LevelDebug}))
}

// infoLogger keeps what a request says out of a log that is read when a test fails.
func infoLogger(w io.Writer) *slog.Logger {
	return slog.New(slog.NewTextHandler(w, &slog.HandlerOptions{Level: slog.LevelWarn}))
}

// consoleProc is the console as a process that can be stopped and started again: the same address and the same
// database, a new Console with none of the memory of the old one. Stopping closes every connection, as the end
// of a process does.
type consoleProc struct {
	t    *testing.T
	st   *store.Store
	logs *syncBuffer
	addr string
	port *port
	// dataDir is the console's data directory, which holds the files of messages.
	dataDir string
	// dbURL is the console's own disposable database, for a test that sets up what no route of the harness makes.
	dbURL string

	mu   sync.Mutex
	con  *console.Console
	srv  *http.Server
	done chan struct{}
}

func startConsole(t *testing.T) *consoleProc {
	t.Helper()
	dbURL := storetest.DatabaseURL(t)
	st, err := store.Open(context.Background(), dbURL)
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(st.Close)
	if err := st.Migrate(context.Background()); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	c := &consoleProc{t: t, st: st, dbURL: dbURL, logs: &syncBuffer{}, port: holdPort(t), dataDir: t.TempDir()}
	c.addr = c.port.ln.Addr().String()
	c.serve(c.port.open())
	t.Cleanup(c.Stop)
	t.Cleanup(func() {
		if t.Failed() {
			t.Logf("the console's log:\n%s", c.logs.String())
		}
	})
	return c
}

// URL is where the console is, and what its join strings say.
func (c *consoleProc) URL() string { return "http://" + c.addr }

func (c *consoleProc) serve(ln net.Listener) {
	c.t.Helper()
	env := map[string]string{
		console.EnvDatabaseURL:    "postgres://atc_tower@localhost/atc_tower",
		console.EnvOwnerTokenHash: protocol.Digest(ownerToken),
		console.EnvOwnerLogin:     ownerLogin,
		console.EnvBaseURL:        c.URL(),
		console.EnvDataDir:        c.dataDir,
	}
	cfg, err := console.LoadConfig(func(name string) string { return env[name] })
	if err != nil {
		c.t.Fatal(err)
	}
	// The grace of the snapshot rule spares a lane that changed in the last 15 seconds, because a snapshot may be
	// older than the change. Here a snapshot crosses a loopback connection, so a second is as safe, and a test
	// that ends a session does not wait 15 seconds for it.
	msgs := messaging.New()
	// The terminal and coordinators modules take the coordinators' tools, atc launch among them (roles.md, "Tests").
	term := terminal.New()
	con, err := console.New(cfg, c.st, console.WithLogger(infoLogger(c.logs)), console.WithWatchPoll(20*time.Millisecond),
		console.WithSnapshotGrace(time.Second),
		console.WithModules(metrics.New(), msgs, requests.New(msgs), term, coordinators.New(term), work.New()))
	if err != nil {
		c.t.Fatal(err)
	}
	srv := &http.Server{Handler: con.Handler(), ReadHeaderTimeout: 10 * time.Second}
	done := make(chan struct{})
	go func() {
		defer close(done)
		if err := srv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
			c.t.Errorf("the console's server: %v", err)
		}
	}()
	c.mu.Lock()
	c.con, c.srv, c.done = con, srv, done
	c.mu.Unlock()
}

// Stop ends the console: open streams end, and every connection closes.
func (c *consoleProc) Stop() {
	c.mu.Lock()
	con, srv, done := c.con, c.srv, c.done
	c.con, c.srv, c.done = nil, nil, nil
	c.mu.Unlock()
	if srv == nil {
		return
	}
	con.Close()
	_ = srv.Close()
	<-done
	c.port.shut()
}

// Start starts a console again on the address it had.
func (c *consoleProc) Start() {
	c.t.Helper()
	c.serve(c.port.open())
}

// port is the console's address, held for the whole test. A console that stops lets go of its connections, not of
// the port: an ephemeral port that is closed can be taken at once by another connection on the machine as its
// source port, and a console started again could then not bind it. While no console runs, a connection is closed
// as soon as it is accepted, which a client sees as a console that is away.
type port struct {
	ln net.Listener

	mu  sync.Mutex
	cur *portListener // the running console's, or nil
}

func holdPort(t *testing.T) *port {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	p := &port{ln: ln}
	accepted := make(chan struct{})
	go func() {
		defer close(accepted)
		p.accept()
	}()
	t.Cleanup(func() {
		_ = ln.Close()
		<-accepted
	})
	return p
}

// accept hands each connection to the running console, until the port closes.
func (p *port) accept() {
	for {
		conn, err := p.ln.Accept()
		if err != nil {
			return
		}
		p.mu.Lock()
		cur := p.cur
		p.mu.Unlock()
		if cur == nil {
			_ = conn.Close()
			continue
		}
		select {
		case cur.conns <- conn:
		case <-cur.closed:
			_ = conn.Close()
		}
	}
}

// open gives a console that starts the listener it serves.
func (p *port) open() net.Listener {
	l := &portListener{addr: p.ln.Addr(), conns: make(chan net.Conn), closed: make(chan struct{})}
	p.mu.Lock()
	p.cur = l
	p.mu.Unlock()
	return l
}

// shut closes the running console's listener: the port stays, and refuses connections until open.
func (p *port) shut() {
	p.mu.Lock()
	cur := p.cur
	p.cur = nil
	p.mu.Unlock()
	if cur != nil {
		_ = cur.Close()
	}
}

// portListener is one console's view of the port. Closing it ends that console's Serve and leaves the port open.
type portListener struct {
	addr   net.Addr
	conns  chan net.Conn
	closed chan struct{}
	once   sync.Once
}

func (l *portListener) Accept() (net.Conn, error) {
	select {
	case conn := <-l.conns:
		return conn, nil
	case <-l.closed:
		return nil, net.ErrClosed
	}
}

func (l *portListener) Close() error {
	l.once.Do(func() { close(l.closed) })
	return nil
}

func (l *portListener) Addr() net.Addr { return l.addr }

// owner is the owner's browser: the header tailscale serve adds, the origin of the console, and the session
// cookie once it has signed in.
type owner struct {
	t      *testing.T
	base   string
	client *http.Client
	cookie *http.Cookie
}

func newOwner(t *testing.T, c *consoleProc) *owner {
	t.Helper()
	o := &owner{t: t, base: c.URL(), client: &http.Client{Timeout: 10 * time.Second}}
	var login struct {
		Login string `json:"login"`
	}
	for _, cookie := range o.do(http.MethodPost, "/v1/session", map[string]string{"token": ownerToken}, &login) {
		if cookie.Name == console.SessionCookie {
			o.cookie = cookie
		}
	}
	if o.cookie == nil || login.Login != ownerLogin {
		t.Fatalf("sign-in set no session cookie, or the wrong login %q", login.Login)
	}
	return o
}

// answer is what the console said to one request.
type answer struct {
	status  int
	cookies []*http.Cookie
	body    []byte
}

// do makes one request and decodes the answer into out, which may be nil. It fails the test on any answer but
// 2xx, and returns the cookies the console set.
func (o *owner) do(method, path string, body, out any) []*http.Cookie {
	o.t.Helper()
	got, err := o.try(method, path, body)
	if err != nil {
		o.t.Fatalf("%s %s: %v", method, path, err)
	}
	if got.status/100 != 2 {
		o.t.Fatalf("%s %s = %d %s", method, path, got.status, got.body)
	}
	if out != nil {
		if err := json.Unmarshal(got.body, out); err != nil {
			o.t.Fatalf("%s %s: not JSON for %T: %v\n%s", method, path, out, err, got.body)
		}
	}
	return got.cookies
}

// try makes one request and returns what it got, for a caller that expects a failure.
func (o *owner) try(method, path string, body any) (answer, error) {
	var reader io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			return answer{}, err
		}
		reader = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(context.Background(), method, o.base+path, reader)
	if err != nil {
		return answer{}, err
	}
	req.Header.Set(console.HeaderTailscaleLogin, ownerLogin)
	if body != nil {
		req.Header.Set("Content-Type", protocol.MediaJSON)
	}
	if method != http.MethodGet {
		req.Header.Set("Origin", o.base)
	}
	if o.cookie != nil {
		req.AddCookie(o.cookie)
	}
	resp, err := o.client.Do(req)
	if err != nil {
		return answer{}, err
	}
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(resp.Body)
	return answer{status: resp.StatusCode, cookies: resp.Cookies(), body: raw}, err
}

// joinString makes a join token for a machine, as the owner does in the web UI.
func (o *owner) joinString(machine string) string {
	o.t.Helper()
	var created protocol.JoinTokenCreated
	o.do(http.MethodPost, protocol.PathJoinTokens, protocol.CreateJoinToken{MachineName: machine}, &created)
	return created.JoinString
}

// sessions lists every session of the console, the ended ones too, oldest first.
func (o *owner) sessions() []console.SessionView {
	o.t.Helper()
	var list struct {
		Sessions []console.SessionView `json:"sessions"`
	}
	o.do(http.MethodGet, "/v1/sessions?live=0&limit=1000", nil, &list)
	return list.Sessions
}

// machine returns a machine as the owner sees it.
func (o *owner) machine(id string) console.MachineView {
	o.t.Helper()
	var view console.MachineView
	o.do(http.MethodGet, "/v1/machines/"+id, nil, &view)
	return view
}

// events lists the events of a type, or of a session when lane is not empty, or the events of that type about
// that session when both are. The route takes one filter, so a session's events are filtered by type here.
func (o *owner) events(eventType, lane string) []protocol.EventRecord {
	o.t.Helper()
	path := "/v1/events?limit=1000"
	switch {
	case lane != "":
		path += "&subject_kind=session&subject_id=" + lane
	case eventType != "":
		path += "&type=" + eventType
	}
	var list struct {
		Events []protocol.EventRecord `json:"events"`
	}
	o.do(http.MethodGet, path, nil, &list)
	if lane == "" || eventType == "" {
		return list.Events
	}
	var out []protocol.EventRecord
	for _, e := range list.Events {
		if e.Type == eventType {
			out = append(out, e)
		}
	}
	return out
}
