package metrics

import (
	"net/http"

	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/store"
)

const pathSubscriptions = "/v1/usage/subscriptions"

func (m *Module) getSubscriptions(st *store.Store) func(http.ResponseWriter, *http.Request) error {
	return func(w http.ResponseWriter, r *http.Request) error {
		ctx := r.Context()
		win, err := parseRange(r.URL.Query(), m.now())
		if err != nil {
			return err
		}
		machines, err := st.ListMachines(ctx, true)
		if err != nil {
			return err
		}
		params := r.URL.Query()
		if p := params.Get("provider"); p != "" && !protocol.ValidProvider(p) {
			return protocol.Invalid("provider is claude or codex")
		}
		usage, err := st.SubscriptionUsage(ctx, store.SeriesQuery{From: win.from, To: win.to, StepMs: store.StepMinute, Provider: params.Get("provider"),
			MachineID: resolveMachine(machines, params.Get("machine")), Project: params.Get("project"), LaneID: params.Get("lane")})
		if err != nil {
			return err
		}
		subscriptions, err := st.ListSubscriptions(ctx)
		if err != nil {
			return err
		}
		assignments, err := st.MachineSubscriptions(ctx)
		if err != nil {
			return err
		}
		protocol.WriteJSON(w, http.StatusOK, map[string]any{"subscriptions": subscriptions, "assignments": assignments, "usage": usage, "from": win.from, "to": win.to, "estimate": EstimateLabel})
		return nil
	}
}

func (m *Module) createSubscription(st *store.Store) func(http.ResponseWriter, *http.Request) error {
	return func(w http.ResponseWriter, r *http.Request) error {
		var p struct {
			Provider string `json:"provider"`
			Name     string `json:"name"`
		}
		if err := protocol.DecodeBody(w, r, &p); err != nil {
			return err
		}
		s, err := st.CreateSubscription(r.Context(), p.Provider, p.Name)
		if err != nil {
			return err
		}
		protocol.WriteJSON(w, http.StatusCreated, s)
		return nil
	}
}

func (m *Module) renameSubscription(st *store.Store) func(http.ResponseWriter, *http.Request) error {
	return func(w http.ResponseWriter, r *http.Request) error {
		var p struct {
			Name string `json:"name"`
		}
		if err := protocol.DecodeBody(w, r, &p); err != nil {
			return err
		}
		if err := st.RenameSubscription(r.Context(), r.PathValue("id"), p.Name); err != nil {
			return err
		}
		protocol.WriteJSON(w, http.StatusOK, map[string]bool{"ok": true})
		return nil
	}
}

func (m *Module) mergeSubscription(st *store.Store) func(http.ResponseWriter, *http.Request) error {
	return func(w http.ResponseWriter, r *http.Request) error {
		var p struct {
			TargetID string `json:"target_id"`
		}
		if err := protocol.DecodeBody(w, r, &p); err != nil {
			return err
		}
		if err := st.MergeSubscriptions(r.Context(), r.PathValue("id"), p.TargetID); err != nil {
			return err
		}
		protocol.WriteJSON(w, http.StatusOK, map[string]bool{"ok": true})
		return nil
	}
}

func (m *Module) assignSubscription(st *store.Store) func(http.ResponseWriter, *http.Request) error {
	return func(w http.ResponseWriter, r *http.Request) error {
		var p struct {
			Machine        string `json:"machine"`
			Provider       string `json:"provider"`
			SubscriptionID string `json:"subscription_id"`
		}
		if err := protocol.DecodeBody(w, r, &p); err != nil {
			return err
		}
		machines, err := st.ListMachines(r.Context(), false)
		if err != nil {
			return err
		}
		if err := st.AssignSubscription(r.Context(), resolveMachine(machines, p.Machine), p.Provider, p.SubscriptionID); err != nil {
			return err
		}
		protocol.WriteJSON(w, http.StatusOK, map[string]bool{"ok": true})
		return nil
	}
}
