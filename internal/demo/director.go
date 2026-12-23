package demo

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"strconv"
	"sync"
	"time"

	"github.com/bkuberek/codeatc/internal/demo/actor"
	"github.com/bkuberek/codeatc/internal/protocol"
)

// director runs the demo's sessions (demo.md, "Director"): it knows which part each lane plays, tells each actor what
// to show and to do, sets the state its machine's source reports, and runs the live story. Actors reach it on a
// Unix socket in the demo's directory, which also takes the story's controls.
type director struct {
	log *slog.Logger
	ctx context.Context

	mu       sync.Mutex
	lanes    map[string]*lane
	projects map[string]string // project ID to slug
	slugs    map[string]string // slug to project ID
	threads  map[string]string // Codex thread to lane
	calls    map[string]chan actor.Result
	seq      int
	scripts  map[string]script
	story    *story
	// watched are the parts of launches that wait for an approval, by item.
	watched map[string]Session
	// owner is the owner's client, for what a script does in the browser's place (a stop) and to learn the part
	// of a lane the director was not told of.
	owner *ownerClient
	// resolving holds the lanes whose part is being looked up.
	resolving map[string]bool
}

// lane is one session the director knows.
type lane struct {
	id   string
	src  *source
	part *Session
	// hello is what the actor said of itself; nil until it connects.
	hello  *actor.Hello
	outbox []actor.Step
	wake   chan struct{}
	input  chan string
	// playing is true once its script started.
	playing bool
	cancel  context.CancelFunc
}

// script is what a session does: it runs until its context ends or it returns.
type script func(p *play)

func newDirector(ctx context.Context, log *slog.Logger) *director {
	d := &director{
		log: log, ctx: ctx, lanes: map[string]*lane{}, projects: map[string]string{}, slugs: map[string]string{},
		threads: map[string]string{}, calls: map[string]chan actor.Result{}, watched: map[string]Session{},
		story: newStory(), resolving: map[string]bool{},
	}
	d.scripts = scripts()
	return d
}

func (d *director) laneLocked(id string) *lane {
	l, ok := d.lanes[id]
	if !ok {
		l = &lane{id: id, wake: make(chan struct{}, 1), input: make(chan string, 16)}
		d.lanes[id] = l
	}
	return l
}

// noteLane is told by a machine's source of a lane it launched.
func (d *director) noteLane(id string, src *source) {
	d.mu.Lock()
	l := d.laneLocked(id)
	l.src = src
	d.threads[threadOf(id)] = id
	d.mu.Unlock()
	d.maybePlay(id)
}

// assign gives a lane its part, from the answer to its launch.
func (d *director) assign(id string, part Session) {
	d.mu.Lock()
	l := d.laneLocked(id)
	p := part
	l.part = &p
	d.mu.Unlock()
	d.maybePlay(id)
}

// addProject tells the director a project's ID.
func (d *director) addProject(id, slug string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.projects[id], d.slugs[slug] = slug, id
}

func (d *director) projectSlug(id string) string {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.projects[id]
}

func (d *director) projectID(slug string) string {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.slugs[slug]
}

// working counts the sessions of a machine that work, for its sampler.
func (d *director) working(machine string) int {
	d.mu.Lock()
	var srcs []*source
	for _, l := range d.lanes {
		if l.src != nil && l.src.machine == machine {
			srcs = append(srcs, l.src)
		}
	}
	d.mu.Unlock()
	n := 0
	seen := map[*source]bool{}
	for _, s := range srcs {
		if seen[s] {
			continue
		}
		seen[s] = true
		s.mu.Lock()
		for _, r := range s.rows {
			if !r.ended && r.row.State == protocol.StateWorking {
				n++
			}
		}
		s.mu.Unlock()
	}
	return n
}

// maybePlay starts a lane's script once the lane has its part, its source and its actor.
func (d *director) maybePlay(id string) {
	d.mu.Lock()
	l := d.lanes[id]
	if l != nil && !l.playing && l.part == nil && l.src != nil && l.hello != nil && !d.resolving[id] {
		// A lane no launch of the director's made: look its part up once the console knows it.
		d.resolving[id] = true
		d.mu.Unlock()
		go func() {
			time.Sleep(1500 * time.Millisecond)
			if part := d.partOf(d.ctx, id); part != nil {
				d.assign(id, *part)
			}
		}()
		return
	}
	if l == nil || l.playing || l.part == nil || l.src == nil || l.hello == nil {
		d.mu.Unlock()
		return
	}
	run, ok := d.scripts[l.part.Script]
	if !ok {
		d.mu.Unlock()
		d.log.Warn("demo: no such script", "script", l.part.Script)
		return
	}
	l.playing = true
	ctx, cancel := context.WithCancel(d.ctx)
	l.cancel = cancel
	p := &play{d: d, l: l, ctx: ctx}
	d.mu.Unlock()
	p.describe()
	go func() {
		defer cancel()
		// atcd knows the session by its row: until the row is reported, a call of the actor's is the owner's.
		if p.reported() {
			run(p)
		}
	}()
}

// push queues steps for a lane's actor.
func (d *director) push(id string, steps ...actor.Step) {
	d.mu.Lock()
	l := d.laneLocked(id)
	l.outbox = append(l.outbox, steps...)
	d.mu.Unlock()
	select {
	case l.wake <- struct{}{}:
	default:
	}
}

// serve answers the actors and the story's controls on a Unix socket until ctx ends.
func (d *director) serve(ctx context.Context, path string) error {
	_ = os.Remove(path)
	ln, err := net.Listen("unix", path)
	if err != nil {
		return err
	}
	if err := os.Chmod(path, 0o600); err != nil {
		_ = ln.Close()
		return err
	}
	mux := http.NewServeMux()
	mux.HandleFunc("POST /actor/next", d.next)
	mux.HandleFunc("POST /actor/result", d.result)
	mux.HandleFunc("POST /actor/input", d.typed)
	mux.HandleFunc("POST /actor/queue", d.queued)
	mux.HandleFunc("POST /story/restart", d.restartStory)
	mux.HandleFunc("GET /story", d.storyStatus)
	srv := &http.Server{Handler: mux, ReadHeaderTimeout: 5 * time.Second}
	go func() {
		<-ctx.Done()
		_ = srv.Close()
	}()
	if err := srv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

func decode(w http.ResponseWriter, r *http.Request, v any) bool {
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(v); err != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return false
	}
	return true
}

func reply(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}

// next answers an actor's long poll with its queued steps, waiting up to 20 seconds for some.
func (d *director) next(w http.ResponseWriter, r *http.Request) {
	var hello actor.Hello
	if !decode(w, r, &hello) || hello.Lane == "" {
		return
	}
	d.mu.Lock()
	l := d.laneLocked(hello.Lane)
	first := l.hello == nil
	h := hello
	l.hello = &h
	d.mu.Unlock()
	if first {
		d.maybePlay(hello.Lane)
	}
	timer := time.NewTimer(20 * time.Second)
	defer timer.Stop()
	for {
		d.mu.Lock()
		steps := l.outbox
		l.outbox = nil
		d.mu.Unlock()
		if len(steps) > 0 {
			reply(w, steps)
			return
		}
		select {
		case <-l.wake:
		case <-timer.C:
			reply(w, []actor.Step{})
			return
		case <-r.Context().Done():
			return
		}
	}
}

func (d *director) result(w http.ResponseWriter, r *http.Request) {
	var res actor.Result
	if !decode(w, r, &res) {
		return
	}
	d.mu.Lock()
	ch := d.calls[res.ID]
	delete(d.calls, res.ID)
	d.mu.Unlock()
	if ch != nil {
		ch <- res
	}
	w.WriteHeader(http.StatusNoContent)
}

func (d *director) typed(w http.ResponseWriter, r *http.Request) {
	var in actor.Input
	if !decode(w, r, &in) {
		return
	}
	d.mu.Lock()
	l := d.lanes[in.Lane]
	d.mu.Unlock()
	if l != nil {
		select {
		case l.input <- in.Text:
		default:
		}
	}
	w.WriteHeader(http.StatusNoContent)
}

// queued takes a message that `codex queue` delivered, and passes it to the actor of its thread, which admits it.
func (d *director) queued(w http.ResponseWriter, r *http.Request) {
	var q actor.Queued
	if !decode(w, r, &q) {
		return
	}
	d.mu.Lock()
	id, ok := d.threads[q.Thread]
	var l *lane
	if ok {
		l = d.lanes[id]
	}
	d.mu.Unlock()
	if l == nil {
		http.Error(w, "no such thread", http.StatusNotFound)
		return
	}
	d.push(id, actor.Step{Op: actor.OpAdmit, Text: q.Message})
	select {
	case l.input <- q.Message:
	default:
	}
	w.WriteHeader(http.StatusNoContent)
}

// call makes an actor call atcd's socket and waits for what it returned.
func (d *director) call(ctx context.Context, lane, call string, body any, out any) error {
	d.mu.Lock()
	d.seq++
	id := lane + ":" + strconv.Itoa(d.seq)
	ch := make(chan actor.Result, 1)
	d.calls[id] = ch
	d.mu.Unlock()
	d.push(lane, actor.Step{Op: actor.OpCall, ID: id, Call: call, Body: body})
	select {
	case res := <-ch:
		if res.Error != "" {
			return errors.New(res.Error)
		}
		if out != nil && len(res.Answer) > 0 {
			return json.Unmarshal(res.Answer, out)
		}
		return nil
	case <-ctx.Done():
		d.mu.Lock()
		delete(d.calls, id)
		d.mu.Unlock()
		return ctx.Err()
	case <-time.After(45 * time.Second):
		return fmt.Errorf("the actor of %s did not answer", lane)
	}
}

func threadOf(lane string) string { return actor.ThreadOf(lane) }
