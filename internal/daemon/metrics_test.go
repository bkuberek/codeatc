package daemon_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"os"
	"testing"
	"time"

	"github.com/bkuberek/codeatc/internal/daemon"
	"github.com/bkuberek/codeatc/internal/daemon/journal"
	"github.com/bkuberek/codeatc/internal/daemon/usage"
	"github.com/bkuberek/codeatc/internal/localapi"
	"github.com/bkuberek/codeatc/internal/protocol"
)

const (
	metricsSession = "6f1c0000-0000-4000-8000-000000000000" // the session of the OTLP sample of internal/otel
	metricsLane    = "01KC0000000000000000000A01"
)

// TestMetricsRunsBesideTheDaemonAndJournalsItsOpenMinutesWhenTheDaemonStops proves the seam of
// daemon.Config.Metrics with the real collector: the receiver hands its batches to the collector's sink, the
// collector names the session through discovery's snapshot, and a graceful stop of atcd flushes the open minute to
// the journal before the journal closes.
func TestMetricsRunsBesideTheDaemonAndJournalsItsOpenMinutesWhenTheDaemonStops(t *testing.T) {
	r := newRig(t)
	collector := usage.New(usage.Options{Machine: "gamma", Home: t.TempDir(), StateDir: r.paths.Dir})
	started := time.Now()
	r.source.setRows(true, protocol.SessionRow{
		LaneID: metricsLane, Generation: 3, Provider: protocol.ProviderClaude, Kind: protocol.KindObserved, PID: 4100,
		ProcessStartedAt: started.UnixMilli() - 60_000, ProviderSessionID: metricsSession, CWD: "/home/user/scratch",
		State: protocol.StateWorking, StateAt: started.UnixMilli(),
	})
	run := r.start(func(c *daemon.Config) {
		c.OTLPAddr = "127.0.0.1:0"
		c.Metrics = collector
	})
	var addr string
	eventually(t, "the receiver", func() bool {
		status, err := localapi.NewClient(r.paths.Socket).Status(context.Background())
		addr = status.OTLP.Addr
		return err == nil && status.OTLP.Listening
	})
	raw, err := os.ReadFile("../otel/testdata/claude_metrics.json")
	if err != nil {
		t.Fatal(err)
	}
	response, err := http.Post("http://"+addr+"/v1/metrics", "application/json", bytes.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	response.Body.Close()
	if response.StatusCode != http.StatusOK {
		t.Fatalf("the receiver answered %d", response.StatusCode)
	}
	if err := run.Stop(); err != nil {
		t.Fatal(err)
	}

	j, err := journal.Open(r.paths.Journal)
	if err != nil {
		t.Fatal(err)
	}
	defer j.Close()
	events, err := j.Pending(context.Background(), 0, 1000, 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	var rollup *protocol.Event
	for i := range events {
		var candidate protocol.UsageMinute
		if events[i].Type == protocol.EventUsageMinute && json.Unmarshal(events[i].Data, &candidate) == nil && candidate.Model == "claude-opus-5-5" {
			rollup = &events[i]
		}
	}
	if rollup == nil {
		t.Fatalf("no rollup was journaled: %v", eventTypes2(events))
	}
	var u protocol.UsageMinute
	if err := json.Unmarshal(rollup.Data, &u); err != nil {
		t.Fatal(err)
	}
	if string(rollup.LaneID) != metricsLane || rollup.Generation != 3 || u.InputTokens != 1200 || u.ProviderSessionID != metricsSession {
		t.Errorf("rollup = lane %q generation %d %+v", rollup.LaneID, rollup.Generation, u)
	}
	if u.CostUSD == nil || *u.CostUSD != 0.0421 {
		t.Errorf("the CLI's own cost figure was lost: %v", u.CostUSD)
	}
}

func eventTypes2(events []protocol.Event) []string {
	var out []string
	for _, e := range events {
		out = append(out, e.Type)
	}
	return out
}

func TestTheDefaultTelemetrySinkIsTheMetricsSinkWhenThereIsOne(t *testing.T) {
	r := newRig(t)
	// A Metrics with no Telemetry: the receiver must feed it. The collector counts what it accepts.
	collector := usage.New(usage.Options{Machine: "gamma", Home: t.TempDir(), StateDir: r.paths.Dir})
	r.start(func(c *daemon.Config) {
		c.OTLPAddr = "127.0.0.1:0"
		c.Metrics = collector
	})
	var addr string
	eventually(t, "the receiver", func() bool {
		status, err := localapi.NewClient(r.paths.Socket).Status(context.Background())
		addr = status.OTLP.Addr
		return err == nil && status.OTLP.Listening
	})
	raw, err := os.ReadFile("../otel/testdata/claude_metrics.json")
	if err != nil {
		t.Fatal(err)
	}
	response, err := http.Post("http://"+addr+"/v1/metrics", "application/json", bytes.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	response.Body.Close()
	if collector.Stats().Records < 3 {
		t.Errorf("records = %d: the sample's data points did not reach the collector", collector.Stats().Records)
	}
}
