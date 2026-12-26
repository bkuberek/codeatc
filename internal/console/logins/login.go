package logins

import (
	"context"
	"net/url"
	"sync"
	"time"

	"github.com/coder/websocket"

	"github.com/bkuberek/codeatc/internal/console/messaging"
	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/protocol/link"
	"github.com/bkuberek/codeatc/internal/store"
)

// The states of a login (console-api.md, "Subscriptions and provider sign-in").
const (
	StateStarting          = "starting"
	StateWaitingForCode    = "waiting_for_code"
	StateWaitingForBrowser = "waiting_for_browser"
	StateSubmitting        = "submitting"
)

// View is a login as the owner's API answers it. It never holds the code.
type View struct {
	ID         string `json:"id"`
	MachineID  string `json:"machine_id"`
	Provider   string `json:"provider"`
	Method     string `json:"method"`
	State      string `json:"state"`
	URL        string `json:"url,omitempty"`
	URLHost    string `json:"url_host,omitempty"`
	DeviceCode string `json:"device_code,omitempty"`
	NeedsCode  bool   `json:"needs_code"`
	Message    string `json:"message,omitempty"`
	Reason     string `json:"reason,omitempty"`
	SignIn     string `json:"sign_in,omitempty"`
	StartedAt  int64  `json:"started_at"`
	ExpiresAt  int64  `json:"expires_at"`
	FinishedAt *int64 `json:"finished_at"`
}

// login is one sign-in, in memory only.
type login struct {
	m                    *Module
	id, relayID          string
	machineID, machine   string
	provider, method     string
	item                 protocol.RelayItem
	startedAt, expiresAt int64
	owner                string

	opened chan struct{}
	done   chan struct{}

	mu         sync.Mutex
	conn       *websocket.Conn
	state      string
	url        string
	deviceCode string
	needsCode  bool
	codeSent   bool
	message    string
	reason     string
	signIn     string
	finishedAt *int64

	writeMu sync.Mutex
}

// over says the login finished.
func (l *login) over() bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.finishedAt != nil
}

// waitingOpen says the login's relay is still to be opened.
func (l *login) waitingOpen() bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.conn == nil && l.finishedAt == nil
}

// view is the login as the API answers it.
func (l *login) view() View {
	l.mu.Lock()
	defer l.mu.Unlock()
	v := View{
		ID: l.id, MachineID: l.machineID, Provider: l.provider, Method: l.method, State: l.state,
		NeedsCode: l.needsCode && !l.codeSent && l.finishedAt == nil, Message: l.message, Reason: l.reason, SignIn: l.signIn,
		StartedAt: l.startedAt, ExpiresAt: l.expiresAt, FinishedAt: l.finishedAt,
	}
	if l.finishedAt == nil {
		v.URL, v.DeviceCode = l.url, l.deviceCode
		if u, err := url.Parse(l.url); err == nil && l.url != "" {
			v.URLHost = u.Hostname()
		}
	}
	return v
}

// attach joins atcd's socket to the login and starts reading it.
func (l *login) attach(conn *websocket.Conn) bool {
	l.mu.Lock()
	if l.finishedAt != nil || l.conn != nil {
		l.mu.Unlock()
		return false
	}
	conn.SetReadLimit(protocol.MaxRelayMessageBytes)
	l.conn = conn
	close(l.opened)
	l.mu.Unlock()
	go l.read(conn)
	return true
}

// run waits for the relay to open and ends the login when it did not, when its limit passes, or when the console
// shuts down.
func (l *login) run() {
	open := time.NewTimer(l.m.opts.openWait)
	defer open.Stop()
	select {
	case <-l.opened:
	case <-open.C:
		l.finish(protocol.LoginFailed, protocol.LoginReasonUnreachable, l.machine+" did not open the relay: is it online, and is its atcd running?", "", store.Actor{})
		return
	case <-l.done:
		return
	case <-l.m.routes.Closing():
		l.finish(protocol.LoginFailed, protocol.LoginReasonRelayLost, "The console stopped.", "", store.Actor{})
		return
	}
	limit := time.NewTimer(time.Duration(l.expiresAt-l.m.st.Now().UnixMilli())*time.Millisecond + l.m.opts.grace)
	defer limit.Stop()
	select {
	case <-limit.C:
		l.finish(protocol.LoginTimedOut, protocol.LoginReasonTimedOut, "", "", store.Actor{})
	case <-l.done:
	case <-l.m.routes.Closing():
		l.finish(protocol.LoginFailed, protocol.LoginReasonRelayLost, "The console stopped.", "", store.Actor{})
	}
}

// read takes atcd's frames until the relay ends.
func (l *login) read(conn *websocket.Conn) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() {
		if err := link.KeepAlive(ctx, conn); err != nil && ctx.Err() == nil {
			_ = conn.CloseNow()
		}
	}()
	go func() {
		select {
		case <-l.done:
			cancel()
		case <-ctx.Done():
		}
	}()
	for {
		kind, data, err := conn.Read(ctx)
		if err != nil {
			break
		}
		if kind != websocket.MessageText {
			continue
		}
		frame, err := protocol.DecodeDaemonFrame(data)
		if err != nil {
			l.m.log.Debug("atcd sent a sign-in frame the console does not understand", "error", err)
			continue
		}
		switch f := frame.(type) {
		case protocol.LoginPrompt:
			l.prompted(f)
		case protocol.LoginResult:
			l.finish(f.Outcome, f.Reason, f.Message, f.SignIn, store.Actor{})
		case protocol.Exit:
			l.finish(protocol.LoginFailed, protocol.LoginReasonRelayLost, "The machine ended the sign-in.", "", store.Actor{})
		}
	}
	l.finish(protocol.LoginFailed, protocol.LoginReasonRelayLost, "The relay to the machine ended.", "", store.Actor{})
}

// prompted takes the link atcd read, when it is one of the provider's sign-in pages.
func (l *login) prompted(p protocol.LoginPrompt) {
	if !protocol.ValidLoginURL(l.provider, p.URL) || (l.provider == protocol.ProviderCodex && p.DeviceCode == "") {
		l.finish(protocol.LoginFailed, protocol.LoginReasonUnparsed, "The machine sent a sign-in link that is not "+l.provider+"'s.", "", store.Actor{})
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.finishedAt != nil || l.state != StateStarting {
		return
	}
	l.url, l.deviceCode, l.needsCode = p.URL, p.DeviceCode, p.NeedsCode && l.provider == protocol.ProviderClaude
	if l.needsCode {
		l.state = StateWaitingForCode
	} else {
		l.state = StateWaitingForBrowser
	}
}

// send writes a frame to atcd; false when it could not.
func (l *login) send(ctx context.Context, f protocol.Frame) bool {
	l.mu.Lock()
	conn := l.conn
	l.mu.Unlock()
	if conn == nil {
		return false
	}
	data, err := protocol.EncodeFrame(f)
	if err != nil {
		return false
	}
	l.writeMu.Lock()
	defer l.writeMu.Unlock()
	wctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	return conn.Write(wctx, websocket.MessageText, data) == nil
}

// submit sends the code once. The code is not kept: it is written into one frame and dropped.
func (l *login) submit(ctx context.Context, code string) error {
	l.mu.Lock()
	if l.finishedAt != nil || l.state != StateWaitingForCode || l.codeSent || !l.needsCode {
		l.mu.Unlock()
		return protocol.NewError(protocol.CodeLoginNotWaiting, "this sign-in does not wait for a code")
	}
	l.codeSent, l.state = true, StateSubmitting
	l.mu.Unlock()
	if !l.send(context.WithoutCancel(ctx), protocol.NewLoginCode(code)) {
		l.finish(protocol.LoginFailed, protocol.LoginReasonRelayLost, "The code could not reach the machine.", "", store.Actor{})
	}
	return nil
}

// stop cancels the login for the owner: atcd kills the CLI.
func (l *login) stop(ctx context.Context, owner string) {
	if l.over() {
		return
	}
	l.send(context.WithoutCancel(ctx), protocol.NewLoginCancel())
	l.finish(protocol.LoginCanceled, protocol.LoginReasonCanceled, "", "", store.OwnerActor(owner))
}

// finish ends the login once: it keeps the outcome without the link, writes provider.login_finished and closes the
// relay, which makes atcd kill the CLI if it has not already.
func (l *login) finish(outcome, reason, message, signIn string, actor store.Actor) {
	now := l.m.st.Now().UnixMilli()
	l.mu.Lock()
	if l.finishedAt != nil {
		l.mu.Unlock()
		return
	}
	l.finishedAt = &now
	l.state, l.reason, l.signIn = outcome, reason, signIn
	// Defence in depth: atcd already sanitized the line; the console redacts what looks like a credential too.
	l.message, _ = messaging.Redact(message)
	l.url, l.deviceCode = "", ""
	conn := l.conn
	close(l.done)
	l.mu.Unlock()
	if actor.Kind == "" {
		actor = store.SystemActor
	}
	if _, err := l.m.st.AppendEvent(context.Background(), store.NewEvent{
		Type: protocol.EventProviderLoginFinished, Actor: actor, Subject: store.Subject{Kind: store.SubjectMachine, ID: l.machineID},
		Data: protocol.ProviderLoginFinished{LoginID: l.id, Provider: l.provider, Method: l.method, Outcome: outcome, Reason: reason},
	}); err != nil {
		l.m.log.Warn("provider.login_finished could not be written", "error", err)
	}
	if conn != nil {
		_ = conn.Close(websocket.StatusNormalClosure, "the sign-in ended")
		_ = conn.CloseNow()
	}
	l.m.log.Info("a provider sign-in ended", "machine", l.machine, "provider", l.provider, "outcome", outcome, "reason", reason)
}
