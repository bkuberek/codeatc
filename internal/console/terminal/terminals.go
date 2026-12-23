package terminal

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"time"

	"github.com/bkuberek/codeatc/internal/console"
	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/store"
)

func (m *Module) registerTerminals(r *console.Routes) {
	const path = "/v1/terminals/{terminal_id}"
	r.Owner("POST /v1/machines/{id}/terminals", m.openTerminal)
	r.Owner("GET /v1/terminals", m.listTerminals)
	r.Owner("GET "+path, m.getTerminal)
	r.Owner("POST "+path+"/close", m.closeTerminal)
	r.Owner("GET "+path+"/attach", m.attach, console.Streaming())
	r.Owner("GET "+path+"/pane", m.paneStream, console.Streaming())
	r.Owner("GET "+path+"/pane/scrollback", m.paneScrollback)
	r.Owner("POST "+path+"/pane/input", m.paneInput)
	m.expiries = make(chan store.Terminal, 64)
	r.Go(m.expireTerminals)
}

func (m *Module) terminalMachine(ctx context.Context, ref string) (store.Machine, error) {
	st := m.routes.Store()
	machine, err := st.GetMachine(ctx, ref)
	if errors.Is(err, store.ErrNotFound) {
		return st.GetLiveMachineByName(ctx, ref)
	}
	return machine, err
}

type terminalView struct {
	store.Terminal
	Attached int `json:"attached"`
}

func (m *Module) viewTerminal(t store.Terminal) terminalView {
	v := terminalView{Terminal: t}
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, rel := range m.relays {
		if rel.kind == protocol.RelayAttach && rel.item.TerminalID == t.ID && rel.isOpen() && !rel.isOver() {
			v.Attached++
		}
	}
	return v
}

func (m *Module) openTerminal(w http.ResponseWriter, r *http.Request, owner console.Owner) error {
	var body struct {
		CWD string `json:"cwd"`
	}
	if r.ContentLength != 0 {
		if err := protocol.DecodeBody(w, r, &body); err != nil {
			return err
		}
	}
	machine, err := m.terminalMachine(r.Context(), r.PathValue("id"))
	if err != nil {
		return err
	}
	t, err := m.routes.Store().OpenTerminal(r.Context(), machine.ID, body.CWD, store.OwnerActor(owner.Login))
	if err != nil {
		return err
	}
	select {
	case m.expiries <- t:
	case <-m.routes.Closing():
		return nil
	}
	m.routes.Hub().Poke()
	protocol.WriteJSON(w, http.StatusCreated, map[string]any{"terminal": m.viewTerminal(t)})
	return nil
}

func (m *Module) getTerminal(w http.ResponseWriter, r *http.Request, _ console.Owner) error {
	t, err := m.routes.Store().GetTerminal(r.Context(), r.PathValue("terminal_id"))
	if err != nil {
		return err
	}
	protocol.WriteJSON(w, http.StatusOK, map[string]any{"terminal": m.viewTerminal(t)})
	return nil
}

func (m *Module) closeTerminal(w http.ResponseWriter, r *http.Request, owner console.Owner) error {
	t, changed, err := m.routes.Store().CloseTerminal(r.Context(), r.PathValue("terminal_id"), store.OwnerActor(owner.Login))
	if err != nil {
		return err
	}
	if changed {
		m.routes.Hub().Poke()
	}
	protocol.WriteJSON(w, http.StatusOK, map[string]any{"terminal": m.viewTerminal(t)})
	return nil
}

func (m *Module) listTerminals(w http.ResponseWriter, r *http.Request, _ console.Owner) error {
	q := r.URL.Query()
	id := ""
	if ref := q.Get("machine"); ref != "" {
		machine, err := m.terminalMachine(r.Context(), ref)
		if err != nil {
			return err
		}
		id = machine.ID
	}
	rows, err := m.routes.Store().ListTerminals(r.Context(), id, q.Get("closed") == "1")
	if err != nil {
		return err
	}
	views := make([]terminalView, 0, len(rows))
	for _, t := range rows {
		views = append(views, m.viewTerminal(t))
	}
	protocol.WriteJSON(w, http.StatusOK, map[string]any{"terminals": views})
	return nil
}

type expiryStore interface {
	Now() time.Time
	PendingTerminals(context.Context) ([]store.Terminal, error)
	ExpireTerminal(context.Context, store.Terminal) (bool, error)
}

func (m *Module) expireTerminals(ctx context.Context) {
	runExpiry(ctx, m.routes.Store(), m.expiries, m.routes.Logger(), m.routes.Hub().Poke)
}

// One timer per pending open. Callbacks only signal the loop, which owns all
// database work and stops with the console.
func runExpiry(ctx context.Context, st expiryStore, opens <-chan store.Terminal, log *slog.Logger, poke func()) {
	timers := map[string]*time.Timer{}
	defer func() {
		for _, timer := range timers {
			timer.Stop()
		}
	}()
	due := make(chan store.Terminal)
	schedule := func(t store.Terminal, delay time.Duration) {
		if timers[t.ID] == nil {
			timers[t.ID] = time.AfterFunc(delay, func() {
				select {
				case due <- t:
				case <-ctx.Done():
				}
			})
		}
	}
	pending, err := st.PendingTerminals(ctx)
	for err != nil {
		log.Error("cannot load pending terminals", "error", err)
		select {
		case <-ctx.Done():
			return
		case <-time.After(time.Second):
		}
		pending, err = st.PendingTerminals(ctx)
	}
	for _, t := range pending {
		schedule(t, time.UnixMilli(t.ExpiresAt).Sub(st.Now()))
	}
	for {
		select {
		case <-ctx.Done():
			return
		case t := <-opens:
			schedule(t, time.UnixMilli(t.ExpiresAt).Sub(st.Now()))
		case t := <-due:
			delete(timers, t.ID)
			if ctx.Err() != nil {
				return
			}
			changed, err := st.ExpireTerminal(ctx, t)
			if err != nil && !errors.Is(err, store.ErrNotFound) {
				log.Error("cannot expire terminal", "error", err)
				schedule(t, time.Second)
			} else if changed {
				poke()
			}
		}
	}
}
