package daemon_test

import (
	"bytes"
	"context"
	"errors"
	"net"
	"net/http"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bkuberek/codeatc/internal/daemon"
	"github.com/bkuberek/codeatc/internal/daemon/localsock"
	"github.com/bkuberek/codeatc/internal/localapi"
	"github.com/bkuberek/codeatc/internal/otel"
	"github.com/bkuberek/codeatc/internal/protocol"
)

// localStatus asks the daemon of a rig for its status over the socket, once the socket is there.
func localStatus(t *testing.T, r *rig) (localapi.Status, error) {
	t.Helper()
	client := localapi.NewClient(r.paths.Socket)
	var (
		status localapi.Status
		err    error
	)
	eventually(t, "the local socket", func() bool {
		status, err = client.Status(context.Background())
		return !errors.Is(err, localapi.ErrNotRunning)
	})
	return status, err
}

func TestLocalSocketAnswersStatus(t *testing.T) {
	r := newRig(t)
	r.start(func(c *daemon.Config) { c.OTLPAddr = "127.0.0.1:0" })
	host := r.source.Host(t)
	emitStopped(t, host, 2)
	client := localapi.NewClient(r.paths.Socket)

	var status localapi.Status
	eventually(t, "a connected link with the events confirmed", func() bool {
		var err error
		status, err = client.Status(context.Background())
		return err == nil && status.Console.State == localapi.LinkConnected && status.Events.Confirmed == 2
	})
	if status.Machine.Name != "gamma" || status.Machine.ID != r.identity.MachineID || status.Console.URL != r.identity.ConsoleURL {
		t.Fatalf("status = %+v", status)
	}
	if status.Version != "0.0.0-test" || status.PID != os.Getpid() || status.StartedAt == 0 {
		t.Fatalf("status = %+v", status)
	}
	if status.Console.Epoch != 1 || status.Console.Protocol != 1 || status.Console.LastHeartbeatAt == 0 || status.Console.DesiredRev != 1 {
		t.Fatalf("console = %+v", status.Console)
	}
	if status.Events.LastSeq != 2 || status.Events.Pending != 0 {
		t.Fatalf("events = %+v", status.Events)
	}
	if status.DiscoveryComplete || status.Sessions != 0 {
		t.Fatalf("a daemon with no discovery reports sessions: %+v", status)
	}
	if !status.OTLP.Listening || !strings.HasPrefix(status.OTLP.Addr, "127.0.0.1:") {
		t.Fatalf("otlp = %+v", status.OTLP)
	}
	if status.Caller.PID != os.Getpid() || status.Caller.Kind == "" {
		t.Fatalf("caller = %+v: the daemon identifies this process from the socket", status.Caller)
	}
	if strings.Contains(mustJSON(status), r.credential) {
		t.Fatal("the status holds the credential")
	}
}

func TestLocalSocketIsPrivate(t *testing.T) {
	r := newRig(t)
	r.start()
	if _, err := localStatus(t, r); err != nil {
		t.Fatal(err)
	}
	for path, want := range map[string]os.FileMode{r.paths.Dir: 0o700, r.paths.Socket: 0o600} {
		info, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		if info.Mode().Perm() != want {
			t.Errorf("%s is mode %04o, want %04o", path, info.Mode().Perm(), want)
		}
	}
}

func TestLocalSocketIdentifiesTheSessionOfTheCaller(t *testing.T) {
	r := newRig(t)
	lane := protocol.NewULID()
	// This test process is the agent: the client it uses is itself, and a session row names its PID and start.
	info, err := localsock.SystemProcs().Read(os.Getpid())
	if err != nil {
		t.Fatal(err)
	}
	r.source.setRows(true, protocol.SessionRow{
		LaneID: protocol.NullString(lane), Generation: 2, Provider: protocol.ProviderCodex, Kind: protocol.KindObserved,
		PID: os.Getpid(), ProcessStartedAt: info.StartedAtMs, State: protocol.StateWorking, StateAt: 1,
	})
	r.start()
	if _, err := localStatus(t, r); err != nil {
		t.Fatal(err)
	}
	caller, err := localapi.NewClient(r.paths.Socket).Whoami(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if caller.Kind != localapi.CallerSession || caller.LaneID != lane || caller.Generation != 2 || caller.Provider != protocol.ProviderCodex {
		t.Fatalf("caller = %+v, want the session this process is", caller)
	}
	status, _ := localapi.NewClient(r.paths.Socket).Status(context.Background())
	if status.Sessions != 1 || !status.Discovery || !status.DiscoveryComplete {
		t.Fatalf("status = %+v", status)
	}
}

func TestSocketIsGoneWhenLabdStops(t *testing.T) {
	r := newRig(t)
	run := r.start()
	if _, err := localStatus(t, r); err != nil {
		t.Fatal(err)
	}
	if err := run.Stop(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(r.paths.Socket); err == nil {
		t.Fatal("the socket file stays after atcd stops")
	}
	if _, err := localapi.NewClient(r.paths.Socket).Status(context.Background()); !errors.Is(err, localapi.ErrNotRunning) {
		t.Fatalf("got %v, want ErrNotRunning", err)
	}
}

func TestTelemetryReceiverRunsOnLoopbackAndHandsBatchesToTheSink(t *testing.T) {
	r := newRig(t)
	var got atomic.Int32
	r.start(func(c *daemon.Config) {
		c.OTLPAddr = "127.0.0.1:0"
		c.Telemetry = otel.SinkFunc(func(b otel.Batch) error {
			got.Add(int32(len(b.Records)))
			return nil
		})
	})
	status, err := localStatus(t, r)
	if err != nil {
		t.Fatal(err)
	}
	eventually(t, "the receiver", func() bool {
		status, _ = localapi.NewClient(r.paths.Socket).Status(context.Background())
		return status.OTLP.Listening
	})
	raw, err := os.ReadFile("../otel/testdata/claude_metrics.json")
	if err != nil {
		t.Fatal(err)
	}
	response, err := http.Post("http://"+status.OTLP.Addr+"/v1/metrics", "application/json", bytes.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	response.Body.Close()
	if response.StatusCode != http.StatusOK {
		t.Fatalf("the receiver answered %d", response.StatusCode)
	}
	if got.Load() == 0 {
		t.Fatal("the sink got no records")
	}
}

func TestReceiverThatCannotListenRaisesAWarningAndLabdKeepsRunning(t *testing.T) {
	r := newRig(t)
	taken, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer taken.Close()
	run := r.start(func(c *daemon.Config) { c.OTLPAddr = taken.Addr().String() })
	eventually(t, "a heartbeat that carries the warning", func() bool {
		for _, beat := range r.console.Heartbeats() {
			if beat.Report != nil && len(beat.Report.Warnings) == 1 && beat.Report.Warnings[0] == protocol.WarnOTLPUnavailable {
				return true
			}
		}
		return false
	})
	status, _ := localapi.NewClient(r.paths.Socket).Status(context.Background())
	if status.OTLP.Listening {
		t.Fatal("the receiver says it listens on a port that is taken")
	}
	select {
	case err := <-run.done:
		t.Fatalf("atcd ended with %v", err)
	default:
	}
}

func TestReceiverRefusesAnAddressOffLoopback(t *testing.T) {
	r := newRig(t)
	r.start(func(c *daemon.Config) { c.OTLPAddr = "0.0.0.0:0" })
	eventually(t, "the warning", func() bool {
		status, err := localapi.NewClient(r.paths.Socket).Status(context.Background())
		return err == nil && len(status.Warnings) == 1 && status.Warnings[0] == protocol.WarnOTLPUnavailable
	})
}

func TestSourceThatEndsWithAnErrorIsStartedAgain(t *testing.T) {
	r := newRig(t)
	var starts atomic.Int32
	failing := &restartingSource{testSource: r.source, starts: &starts}
	r.start(func(c *daemon.Config) { c.Source = failing })
	eventually(t, "a second start", func() bool { return starts.Load() >= 2 })
}

// restartingSource fails its first run.
type restartingSource struct {
	*testSource
	starts *atomic.Int32
}

func (s *restartingSource) Run(ctx context.Context, host daemon.Host) error {
	if s.starts.Add(1) == 1 {
		return errors.New("the process table could not be read")
	}
	return s.testSource.Run(ctx, host)
}

func TestSnapshotIsHeldBackUntilDiscoveryIsComplete(t *testing.T) {
	r := newRig(t)
	r.start()
	eventually(t, "heartbeats", func() bool { return len(r.console.Heartbeats()) >= 6 })
	for _, beat := range r.console.Heartbeats() {
		if beat.Snapshot != nil {
			t.Fatal("a snapshot was sent before discovery was complete: the console would end every lane the snapshot lacks")
		}
	}

	row := protocol.SessionRow{
		LaneID: protocol.NullString(protocol.NewULID()), Generation: 1, Provider: protocol.ProviderClaude, Kind: protocol.KindManaged,
		PID: 4242, ProcessStartedAt: 1765600000000, State: protocol.StateIdle, StateAt: 1765600000000,
	}
	r.source.setRows(true, row)
	eventually(t, "the first snapshot", func() bool {
		for _, beat := range r.console.Heartbeats() {
			if beat.Snapshot != nil {
				return true
			}
		}
		return false
	})
	// Then one every third heartbeat.
	eventually(t, "three snapshots", func() bool {
		n := 0
		for _, beat := range r.console.Heartbeats() {
			if beat.Snapshot != nil {
				n++
			}
		}
		return n >= 3
	})
	beats := r.console.Heartbeats()
	last := -1
	for i, beat := range beats {
		if beat.Snapshot == nil {
			continue
		}
		if len(beat.Snapshot.Sessions) != 1 || beat.Snapshot.Sessions[0].PID != 4242 {
			t.Fatalf("snapshot = %s", mustJSON(beat.Snapshot))
		}
		if last >= 0 && i-last != protocol.SnapshotEveryBeats {
			t.Fatalf("snapshots at heartbeats %d and %d: one every %d beats", last, i, protocol.SnapshotEveryBeats)
		}
		last = i
	}
}

// An event journaled after a snapshot was taken reaches the console after the snapshot: no upload overtakes a
// heartbeat that carries one. Otherwise the session.ended of a session that the snapshot still lists would be
// applied first, and the snapshot would then start a new lane for the process that ended.
func TestAnUploadNeverOvertakesASnapshot(t *testing.T) {
	r := newRig(t)
	// Far longer than the 10 ms settle window of an upload here, so an upload that did not wait would arrive
	// during the hold.
	r.console.HoldSnapshots(300 * time.Millisecond)
	r.start()
	host := r.source.Host(t)
	var taken atomic.Int32
	var emitErr atomic.Pointer[error]
	r.source.onSnapshot(func() {
		// Discovery journals the next cycle's events just after the heartbeat took the snapshot of the one before.
		if taken.Add(1) > 3 {
			return
		}
		if _, err := host.Emit(context.Background(), stopped(protocol.NewULID())); err != nil {
			emitErr.Store(&err)
		}
	})
	row := protocol.SessionRow{
		LaneID: protocol.NullString(protocol.NewULID()), Generation: 1, Provider: protocol.ProviderClaude, Kind: protocol.KindManaged,
		PID: 4242, ProcessStartedAt: 1765600000000, State: protocol.StateIdle, StateAt: 1765600000000,
	}
	r.source.setRows(true, row)
	eventually(t, "the three events stored", func() bool { return r.console.HighWater() == 3 })
	if err := emitErr.Load(); err != nil {
		t.Fatal(*err)
	}
	if n := r.console.Overtaken(); n != 0 {
		t.Fatalf("%d uploads reached the console while a heartbeat with a snapshot taken before their events was held", n)
	}
}

func TestEmptyCompleteSnapshotIsSent(t *testing.T) {
	r := newRig(t)
	r.source.setRows(true)
	r.start()
	eventually(t, "a snapshot", func() bool {
		beats := r.console.Heartbeats()
		return len(beats) > 0 && beats[0].Snapshot != nil
	})
	if got := mustJSON(r.console.Heartbeats()[0].Snapshot); got != `{"sessions":[]}` {
		t.Fatalf("snapshot = %s: an empty one is [] and never null", got)
	}
}

func TestSnapshotWithAMalformedRowIsNotSentAtAll(t *testing.T) {
	r := newRig(t)
	good := protocol.SessionRow{
		LaneID: protocol.NullString(protocol.NewULID()), Generation: 1, Provider: protocol.ProviderClaude, Kind: protocol.KindManaged,
		PID: 4242, ProcessStartedAt: 1765600000000, State: protocol.StateIdle, StateAt: 1,
	}
	bad := good
	bad.PID = 0
	r.source.setRows(true, good, bad)
	r.start()
	eventually(t, "heartbeats", func() bool { return len(r.console.Heartbeats()) >= 8 })
	for _, beat := range r.console.Heartbeats() {
		if beat.Snapshot != nil {
			t.Fatalf("a snapshot was sent without the malformed row: %s", mustJSON(beat.Snapshot))
		}
	}
	if !strings.Contains(r.logs.String(), "malformed row") {
		t.Fatal("the malformed row was not logged")
	}
}

func TestLaneAssignmentsOfTheConsoleReachTheSource(t *testing.T) {
	r := newRig(t)
	assignment := protocol.LaneAssignment{PID: 4242, ProcessStartedAt: 1765600000000, LaneID: protocol.NewULID(), Generation: 1}
	invalid := protocol.LaneAssignment{PID: 0, LaneID: "nope", Generation: 1}
	r.console.SetLanes(invalid, assignment)
	r.start()
	eventually(t, "the assignment", func() bool { return len(r.source.assigned()) > 0 })
	for _, got := range r.source.assigned() {
		if got != assignment {
			t.Fatalf("the source was given %+v: only the valid assignment goes through, as the console made it", got)
		}
	}

	// An upload answer carries them as well, and the console repeats them until a row confirms: the source
	// gets each one again and takes it as it takes the first.
	before := len(r.source.assigned())
	host := r.source.Host(t)
	if _, err := host.Emit(context.Background(), stopped(protocol.NewULID())); err != nil {
		t.Fatal(err)
	}
	eventually(t, "an upload", func() bool { return len(r.console.Events()) > 0 })
	eventually(t, "the assignment again", func() bool { return len(r.source.assigned()) > before })
}

func TestAvailabilityChangesAreJournaled(t *testing.T) {
	r := newRig(t)
	sampler := &switchSampler{}
	r.start(func(c *daemon.Config) { c.Sampler = sampler })
	eventually(t, "a heartbeat", func() bool { return len(r.console.Heartbeats()) >= 3 })
	if types := eventTypes(r.console); len(types) != 0 {
		t.Fatalf("a machine that is available from the start journaled %v", types)
	}

	sampler.freeDisk.Store(5 << 30) // below the 10 GiB of the spec
	eventually(t, "the machine to be unavailable", func() bool {
		for _, e := range r.console.Events() {
			if e.Type == protocol.EventMachineAvailabilityChanged && strings.Contains(string(e.Data), `"disk_low"`) {
				return true
			}
		}
		return false
	})
	sampler.freeDisk.Store(500 << 30)
	eventually(t, "the machine to be available again", func() bool {
		events := r.console.Events()
		return len(events) == 2 && strings.Contains(string(events[1].Data), `"available":true`)
	})
	if got := string(r.console.Events()[0].Data); got != `{"available":false,"reasons":["disk_low"]}` {
		t.Fatalf("event data = %s", got)
	}
}

// switchSampler measures a machine whose free disk space the test sets.
type switchSampler struct{ freeDisk atomic.Int64 }

func (s *switchSampler) Sample(ctx context.Context) (daemon.Sample, error) {
	sample, _ := fakeSampler{}.Sample(ctx)
	if free := s.freeDisk.Load(); free > 0 {
		sample.Volumes[0].FreeBytes = free
	}
	return sample, nil
}

func TestHeartbeatReportsTheMachineAndWarnings(t *testing.T) {
	r := newRig(t)
	r.start()
	host := r.source.Host(t)
	host.SetWarning(protocol.WarnUntestedVersion, true)
	host.SetParseRejects(3)
	host.SetWarning("not a valid warning!", true) // ignored, and logged
	eventually(t, "a report with both", func() bool {
		beat, ok := lastBeat(r.console)
		report := beat.Report
		return ok && report != nil && report.ParseRejects == 3 && len(report.Warnings) == 1 && report.Warnings[0] == protocol.WarnUntestedVersion
	})
	host.SetWarning(protocol.WarnUntestedVersion, false)
	eventually(t, "the warning cleared", func() bool {
		beat, ok := lastBeat(r.console)
		return ok && beat.Report != nil && len(beat.Report.Warnings) == 0
	})
}

func TestEmitWorksBeforeTheFirstSessionOpens(t *testing.T) {
	r := newRig(t)
	r.console.SetDown(true)
	r.start()
	host := r.source.Host(t)
	events := emitStopped(t, host, 2)
	time.Sleep(50 * time.Millisecond)
	r.console.SetDown(false)
	eventually(t, "the events", func() bool { return r.console.HighWater() == 2 })
	assertStoredInOrder(t, r.console, events)
}
