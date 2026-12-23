package daemon_test

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"

	"github.com/bkuberek/codeatc/internal/daemon"
	"github.com/bkuberek/codeatc/internal/localapi"
	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/protocol/link"
)

// launchLink is atcd's link to a console that accepts every launch and relaunch, and keeps what atcd forwarded.
type launchLink struct {
	link.Link

	mu         sync.Mutex
	launches   []protocol.LabLaunchRequest
	relaunches []protocol.LabRelaunchRequest
}

func (l *launchLink) LabLaunch(_ context.Context, req protocol.LabLaunchRequest) (protocol.LabLaunchReply, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.launches = append(l.launches, req)
	return protocol.LabLaunchReply{Status: protocol.LabLaunched, LaunchID: req.LaunchID, Created: true}, nil
}

func (l *launchLink) LabRelaunch(_ context.Context, req protocol.LabRelaunchRequest) (protocol.LabLaunchReply, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.relaunches = append(l.relaunches, req)
	return protocol.LabLaunchReply{Status: protocol.LabLaunched, LaunchID: req.LaunchID, LaneID: protocol.NewULID(), Handle: req.LaneID, Generation: 2, Created: true}, nil
}

func (l *launchLink) counts() (int, int) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return len(l.launches), len(l.relaunches)
}

func startWithLaunches(t *testing.T, r *rig) (*launchLink, *localapi.Client) {
	t.Helper()
	stub := &launchLink{}
	r.start(func(c *daemon.Config) {
		c.Dial = func(id daemon.Identity, credential string) (link.Link, error) {
			client, err := link.New(link.ServerLink{URL: id.ConsoleURL, CASHA256: id.CASHA256})
			if err != nil {
				return nil, err
			}
			stub.Link = client.WithIdentity(id.MachineID, credential)
			return stub, nil
		}
	})
	client := localapi.NewClient(r.paths.Socket)
	eventually(t, "an open session", func() bool {
		status, err := client.Status(context.Background())
		return err == nil && status.Console.Epoch > 0
	})
	return stub, client
}

// atcd's socket refuses bad launch options and a bad relaunch before it forwards anything, and forwards a good
// relaunch as the session that asked.
func TestLocalLaunchOptionsAndRelaunchAreCheckedBeforeTheyAreForwarded(t *testing.T) {
	r := newRig(t)
	lane := protocol.NewULID()
	thisProcessIsASession(t, r, lane, 1)
	stub, client := startWithLaunches(t, r)
	ctx := context.Background()

	for name, in := range map[string]protocol.LabLaunch{
		"a relative directory":       {Machine: "alpha", Provider: protocol.ProviderCodex, AddDirs: []string{"src"}},
		"codex_config for Claude":    {Machine: "alpha", Provider: protocol.ProviderClaude, CodexConfig: protocol.CodexConfig{"project_root_markers": []any{".git"}}},
		"a key off the allowlist":    {Machine: "alpha", Provider: protocol.ProviderCodex, CodexConfig: protocol.CodexConfig{"sandbox_mode": "danger-full-access"}},
		"a dotted key":               {Machine: "alpha", Provider: protocol.ProviderCodex, CodexConfig: protocol.CodexConfig{"projects./.trust_level": "trusted"}},
		"nine directories":           {Machine: "alpha", Provider: protocol.ProviderCodex, AddDirs: []string{"/a", "/b", "/c", "/d", "/e", "/f", "/g", "/h", "/i"}},
		"a directory with a dot dot": {Machine: "alpha", Provider: protocol.ProviderCodex, AddDirs: []string{"/a/../b"}},
	} {
		_, err := client.Launch(ctx, in)
		var refused *protocol.Error
		if !errors.As(err, &refused) || refused.Detail.Code != protocol.CodeInvalid {
			t.Errorf("%s: %v, want invalid", name, err)
		}
	}
	long := strings.Repeat("x", protocol.MaxLaunchPrompt+1)
	for name, in := range map[string]protocol.LabRelaunch{
		"no lane":       {},
		"a long prompt": {LaneID: "demo-worker-1", Prompt: &long},
	} {
		_, err := client.Relaunch(ctx, in)
		var refused *protocol.Error
		if !errors.As(err, &refused) || refused.Detail.Code != protocol.CodeInvalid {
			t.Errorf("%s: %v, want invalid", name, err)
		}
	}
	if launches, relaunches := stub.counts(); launches != 0 || relaunches != 0 {
		t.Fatalf("forwarded %d launches and %d relaunches that were refused", launches, relaunches)
	}

	reply, err := client.Relaunch(ctx, protocol.LabRelaunch{LaneID: "demo-worker-1", Resume: true})
	if err != nil || reply.Handle != "demo-worker-1" || !reply.Created {
		t.Fatalf("relaunch = %+v, %v", reply, err)
	}
	stub.mu.Lock()
	got := stub.relaunches[0]
	stub.mu.Unlock()
	if got.Epoch != 1 || got.From != (protocol.SendFrom{Kind: protocol.FromSession, LaneID: lane, Generation: 1}) || !got.Resume || got.LaneID != "demo-worker-1" {
		t.Errorf("forwarded = %+v", got)
	}
	if _, err := client.Launch(ctx, protocol.LabLaunch{Machine: "alpha", Provider: protocol.ProviderCodex, AddDirs: []string{"/srv/a"},
		CodexConfig: protocol.CodexConfig{"project_root_markers": []any{".git", "go.mod"}}}); err != nil {
		t.Fatalf("a launch with good options: %v", err)
	}
}
