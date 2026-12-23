package files

import (
	"context"
	"strconv"
	"sync"
	"time"

	"github.com/coder/websocket"

	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/protocol/link"
	"github.com/bkuberek/codeatc/internal/store"
)

// framesPerRequest holds every frame of one answer: a file of 10 MiB is a head and 20 chunks.
const framesPerRequest = 2 + protocol.MaxBrowseFileBytes/protocol.FileChunkBytes

// relay is one files relay of a project on a machine. It lives in the console's memory only.
type relay struct {
	m         *Module
	id, key   string
	machineID string
	item      protocol.RelayItem

	opened chan struct{}
	done   chan struct{}

	mu      sync.Mutex
	conn    *websocket.Conn
	over    bool
	active  int
	idle    *time.Timer
	nextReq int
	pending map[string]chan protocol.Frame

	writeMu sync.Mutex
}

// acquire returns the relay of a project on a machine, with a request counted on it: the open one, or a new one
// that atcd is asked to open, within the machine's limit of files relays. The caller releases it.
func (m *Module) acquire(ctx context.Context, projectID string, machine store.Machine) (*relay, error) {
	key := projectID + "/" + machine.ID
	m.mu.Lock()
	if rel, ok := m.byKey[key]; ok && rel.join() {
		m.mu.Unlock()
		return rel, rel.waitOpen(ctx, machine.Name)
	}
	n := 0
	for _, rel := range m.relays {
		if rel.machineID == machine.ID {
			n++
		}
	}
	if n >= protocol.MaxFilesRelays {
		m.mu.Unlock()
		return nil, protocol.NewError(protocol.CodeTooManyRelays, "%s reads files for as many views as it may at once: try again shortly", machine.Name)
	}
	rel := &relay{
		m: m, id: protocol.NewULID(), key: key, machineID: machine.ID, opened: make(chan struct{}), done: make(chan struct{}),
		active: 1, pending: map[string]chan protocol.Frame{},
	}
	rel.item = protocol.RelayItem{
		RelayID: rel.id, Kind: protocol.RelayFiles, ReadOnly: true, ProjectID: projectID,
		ExpiresAt: m.st.Now().Add(m.opts.openWait).UnixMilli(),
	}
	m.relays[rel.id], m.byKey[key] = rel, rel
	m.mu.Unlock()
	if err := m.poke(context.WithoutCancel(ctx), machine.ID); err != nil {
		rel.finish("the relay could not be requested")
		return nil, err
	}
	return rel, rel.waitOpen(ctx, machine.Name)
}

// join counts one more request on a relay that is not over.
func (r *relay) join() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.over {
		return false
	}
	r.active++
	if r.idle != nil {
		r.idle.Stop()
		r.idle = nil
	}
	return true
}

// release counts a request out; the last one starts the idle close.
func (r *relay) release() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.active--
	if r.active > 0 || r.over {
		return
	}
	r.idle = time.AfterFunc(r.m.opts.idleClose, func() {
		r.mu.Lock()
		idle := r.active == 0
		r.mu.Unlock()
		if idle {
			r.finish("nobody looks")
		}
	})
}

func (r *relay) isOpen() bool {
	select {
	case <-r.opened:
		return true
	default:
		return false
	}
}

func (r *relay) isOver() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.over
}

// attach joins atcd's socket to the relay and starts reading it.
func (r *relay) attach(conn *websocket.Conn) bool {
	r.mu.Lock()
	if r.over || r.conn != nil {
		r.mu.Unlock()
		return false
	}
	conn.SetReadLimit(protocol.MaxRelayMessageBytes)
	r.conn = conn
	close(r.opened)
	r.mu.Unlock()
	go r.read(conn)
	return true
}

// waitOpen waits for atcd to open the relay; nil when it did. The relay ends when it did not.
func (r *relay) waitOpen(ctx context.Context, machineName string) error {
	if r.isOpen() {
		return nil
	}
	wait := time.NewTimer(r.m.opts.openWait)
	defer wait.Stop()
	select {
	case <-r.opened:
		return nil
	case <-wait.C:
		r.finish("the machine did not open the relay")
	case <-r.done:
	case <-ctx.Done():
		return ctx.Err()
	case <-r.m.routes.Closing():
	}
	return protocol.NewError(protocol.CodeMachineUnreachable, "%s did not open the relay: is it online, and is its atcd running?", machineName)
}

// finish ends the relay and drops it; the first call decides. Every waiting request gets machine_unreachable.
func (r *relay) finish(reason string) {
	r.mu.Lock()
	if r.over {
		r.mu.Unlock()
		return
	}
	r.over = true
	conn := r.conn
	if r.idle != nil {
		r.idle.Stop()
	}
	for id, ch := range r.pending {
		select {
		case ch <- protocol.NewErrorFrame(id, protocol.CodeMachineUnreachable, "the relay to the machine ended"):
		default:
		}
		delete(r.pending, id)
	}
	close(r.done)
	r.mu.Unlock()
	r.m.mu.Lock()
	delete(r.m.relays, r.id)
	if r.m.byKey[r.key] == r {
		delete(r.m.byKey, r.key)
	}
	r.m.mu.Unlock()
	if conn != nil {
		_ = conn.Close(websocket.StatusNormalClosure, reason)
		_ = conn.CloseNow()
	}
}

// read hands atcd's frames to the requests that wait on them, until the relay ends.
func (r *relay) read(conn *websocket.Conn) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() {
		if err := link.KeepAlive(ctx, conn); err != nil && ctx.Err() == nil {
			r.finish("atcd stopped answering")
		}
	}()
	go func() {
		select {
		case <-r.m.routes.Closing():
			r.finish("the console is shutting down")
		case <-r.done:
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
			r.m.log.Debug("atcd sent a files frame the console does not understand", "error", err)
			continue
		}
		if _, ok := frame.(protocol.Exit); ok {
			break
		}
		r.deliver(frame)
	}
	r.finish("the relay ended")
}

// deliver passes a frame to the request it answers. A request holds room for every frame of its answer, so this
// never waits on a slow browser.
func (r *relay) deliver(frame protocol.Frame) {
	id := answerTo(frame)
	r.mu.Lock()
	ch, ok := r.pending[id]
	r.mu.Unlock()
	if !ok {
		return
	}
	select {
	case ch <- frame:
	default:
		r.m.log.Warn("a files answer had more frames than a request holds", "type", frame.FrameType())
	}
}

func answerTo(f protocol.Frame) string {
	switch f := f.(type) {
	case protocol.RootsResult:
		return f.ReqID
	case protocol.ListResult:
		return f.ReqID
	case protocol.FileHead:
		return f.ReqID
	case protocol.FileChunk:
		return f.ReqID
	case protocol.ErrorFrame:
		return f.ReqID
	}
	return ""
}

// ask sends one request and returns the channel of its answer's frames and a function that stops waiting.
func (r *relay) ask(ctx context.Context, build func(reqID string) protocol.Frame) (<-chan protocol.Frame, func(), error) {
	r.mu.Lock()
	if r.over || r.conn == nil {
		r.mu.Unlock()
		return nil, nil, protocol.NewError(protocol.CodeMachineUnreachable, "the relay to the machine is not open")
	}
	r.nextReq++
	reqID := "f" + strconv.Itoa(r.nextReq)
	ch := make(chan protocol.Frame, framesPerRequest)
	r.pending[reqID] = ch
	conn := r.conn
	r.mu.Unlock()
	stop := func() {
		r.mu.Lock()
		delete(r.pending, reqID)
		r.mu.Unlock()
	}
	data, err := protocol.EncodeFrame(build(reqID))
	if err != nil {
		stop()
		return nil, nil, protocol.Invalid("%s", err.Error())
	}
	r.writeMu.Lock()
	wctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	err = conn.Write(wctx, websocket.MessageText, data)
	cancel()
	r.writeMu.Unlock()
	if err != nil {
		stop()
		return nil, nil, protocol.NewError(protocol.CodeMachineUnreachable, "the request could not reach the machine")
	}
	return ch, stop, nil
}

// next waits for the next frame of an answer: AnswerWait for the first, as long again between two.
func (r *relay) next(ctx context.Context, ch <-chan protocol.Frame) (protocol.Frame, error) {
	wait := time.NewTimer(r.m.opts.answerWait)
	defer wait.Stop()
	select {
	case f := <-ch:
		if e, ok := f.(protocol.ErrorFrame); ok {
			return nil, refusal(e)
		}
		return f, nil
	case <-wait.C:
		return nil, protocol.NewError(protocol.CodeMachineUnreachable, "the machine did not answer in time")
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// refusal turns atcd's error frame into the console's refusal (files.md, "The files relay").
func refusal(e protocol.ErrorFrame) error {
	code := protocol.CodeInvalid
	switch e.Code {
	case protocol.FilesErrRootMissing, protocol.CodeNotFound:
		code = protocol.CodeNotFound
	case protocol.FilesErrOutsideRoot, protocol.FilesErrRefused:
		code = protocol.CodeForbidden
	case protocol.CodeTooLarge:
		code = protocol.CodeTooLarge
	case protocol.CodeBusy:
		code = protocol.CodeBusy
	case protocol.CodeMachineUnreachable:
		code = protocol.CodeMachineUnreachable
	}
	return protocol.NewError(code, "%s", e.Message)
}
