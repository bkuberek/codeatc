//go:build browser

package coordinators

import "context"

// WithSupervisorStopped holds the supervisor at its first stage until shutdown,
// so browser fixtures cannot have their queued launches consumed.
func WithSupervisorStopped() Option {
	return func(m *Module) {
		m.stageHook = func(ctx context.Context, _ string) { <-ctx.Done() }
	}
}
