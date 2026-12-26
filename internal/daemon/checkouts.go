package daemon

import (
	"context"
	"os"
	"time"

	"github.com/bkuberek/codeatc/internal/checkout"
	"github.com/bkuberek/codeatc/internal/protocol"
)

// checkoutsEvery is how often atcd checks the registry's checkouts when nothing asks sooner (worker-protocol.md,
// "Heartbeat", checkouts).
const checkoutsEvery = 5 * time.Minute

// CheckoutRechecker is the part of the HandlerHost that checks the registry's checkouts again at once, after a
// clone (worker-protocol.md, "On-demand relay WebSocket").
type CheckoutRechecker interface {
	RecheckCheckouts()
}

// RecheckCheckouts asks the checkouts watcher for a pass now.
func (h hostOf) RecheckCheckouts() {
	if h.d.loop == nil || h.d.loop.registry == nil {
		return
	}
	select {
	case h.d.loop.registry <- struct{}{}:
	default:
	}
}

// watchCheckouts checks every repository of the registry when a desired state changes the registry, when a clone
// asks, and every checkoutsEvery, and keeps the result for the reports.
func (d *daemon) watchCheckouts(ctx context.Context) {
	ticker := time.NewTicker(checkoutsEvery)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-d.loop.registry:
		case <-ticker.C:
		}
		projects := hostOf{d}.Projects()
		if projects == nil {
			continue // no desired state yet
		}
		d.machine.SetCheckouts(d.checkCheckouts(ctx, projects), d.cfg.Now())
	}
}

// checkCheckouts checks each repository of the registry in its order, one at a time, at most protocol.MaxCheckouts.
func (d *daemon) checkCheckouts(ctx context.Context, projects []protocol.ProjectRef) []protocol.CheckoutStatus {
	git := checkout.Git{Env: os.Environ()}
	if path, ok := d.cfg.Prober.Lookup("git"); ok {
		git.Path = path
	}
	nested := protocol.RegistryCheckoutPaths(projects)
	out := []protocol.CheckoutStatus{}
	for _, p := range projects {
		for _, r := range p.Repositories {
			if len(out) == protocol.MaxCheckouts || ctx.Err() != nil {
				return out
			}
			if !protocol.ValidULID(p.ID) || !protocol.ValidULID(r.ID) || r.CheckoutPath == "" {
				continue
			}
			out = append(out, protocol.CheckoutStatus{
				ProjectID: p.ID, RepositoryID: r.ID, Path: r.CheckoutPath, State: checkout.Check(ctx, git, r.RepoURL, r.CheckoutPath, nested),
			})
		}
	}
	return out
}
