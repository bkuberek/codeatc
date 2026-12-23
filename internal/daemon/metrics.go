package daemon

import (
	"context"

	"github.com/bkuberek/codeatc/internal/otel"
)

// Metrics is the part of atcd that turns the CLIs' telemetry and the provider limit files into usage events
// (metrics.md). internal/daemon/usage implements it. It meets the daemon in this interface and nowhere else: the
// sink takes what the OTLP receiver accepts, and Run journals rollups and window readings through the Host, and
// names sessions through the SessionSource, until the context ends. A graceful stop of Run closes and journals
// every open minute.
type Metrics interface {
	// Sink is the telemetry sink of the receiver. It must not wait on the network or the disk.
	Sink() otel.Sink
	// Run runs until ctx ends. It returns nil after a clean stop; the daemon logs an error and runs it again.
	Run(ctx context.Context, host Host, sessions SessionSource) error
}
