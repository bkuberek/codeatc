package demo

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/bkuberek/codeatc/internal/demo/actor"
	"github.com/bkuberek/codeatc/internal/protocol"
)

// quillLedger keeps both lanes and the reviewed head visible independently of the live story.
func quillLedger(head string) string {
	return "# Quill work ledger\n\n## Search\n\n" +
		"| ID | Title | State | Head |\n|---|---|---|---|\n" +
		"| Q-7 | Search index in WebAssembly | building | |\n\n" +
		"## Publishing\n\n| ID | Title | State | Head |\n|---|---|---|---|\n" +
		"| Q-8 | Admonition blocks | approved | `demo/admonitions@" + head + "` |\n" +
		"| Q-9 | Versioned docs switcher | queued | |\n\n" +
		"### Landed\n\n| ID | Title | State | Head |\n|---|---|---|---|\n" +
		"| Q-5 | Incremental rebuilds | done | |\n"
}

func seedLedger(ctx context.Context, git, dir string, now time.Time) error {
	raw, err := os.ReadFile(filepath.Join(dir, ".git", "refs", "heads", "main"))
	if err != nil {
		return err
	}
	head := strings.TrimSpace(string(raw))
	for _, args := range [][]string{{"checkout", "-q", "-b", "demo/admonitions"}, {"commit", "-q", "--allow-empty", "-m", "Refine admonition rendering"}, {"checkout", "-q", "main"}} {
		if err := gitRun(ctx, git, dir, now, args...); err != nil {
			return err
		}
	}
	return os.WriteFile(filepath.Join(dir, "tasks", "ledger.md"), []byte(quillLedger(head)), 0o644)
}

func seedFeatures(ctx context.Context, owner *ownerClient, d *director, f *fleet, t tools, now time.Time) error {
	// Wait for discovery before selecting the parent and setting context usage.
	deadline := time.Now().Add(30 * time.Second)
	var parent, coordinator string
	contextReady := false
	for parent == "" || coordinator == "" || !contextReady {
		d.mu.Lock()
		for id, l := range d.lanes {
			if l.part != nil && l.part.Key == "quill-coord" && l.src != nil {
				l.src.mu.Lock()
				if row := l.src.rows[id]; row != nil && row.row.State == protocol.StateIdle {
					coordinator = id
				}
				l.src.mu.Unlock()
			}
			if l.part != nil && l.part.Key == "harbor-115" && l.hello != nil {
				parent = id
			}
			if l.part != nil && l.part.Key == "harbor-112" && l.src != nil {
				l.src.mu.Lock()
				if row := l.src.rows[id]; row != nil {
					row.contextBase = contextWindow(row.row.Provider) * 92 / 100
					row.sessionAt = time.Time{}
					contextReady = true
				}
				l.src.mu.Unlock()
			}
		}
		d.mu.Unlock()
		if parent != "" && coordinator != "" && contextReady {
			break
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("the feature fixture sessions did not start")
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(100 * time.Millisecond):
		}
	}
	h := f.byName("atlas")
	out, err := exec.CommandContext(ctx, t.tmux, "-S", h.tmuxSocketPath(), "new-session", "-d", "-P", "-F", "#{pane_pid}", "-s", "demo-nested-helper", "sleep 86400").Output()
	if err != nil {
		return fmt.Errorf("nested helper: %w", err)
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(out)))
	if err != nil {
		return err
	}
	id := protocol.NewULID()
	project := d.projectID("harbor")
	h.source.mu.Lock()
	h.source.rows[id] = &liveRow{row: protocol.SessionRow{
		Generation: 1, Provider: protocol.ProviderCodex, Kind: protocol.KindObserved,
		PID: pid, ProcessStartedAt: now.UnixMilli(), ProviderSessionID: threadOf(id), ParentLaneID: parent,
		ProjectID: project, Title: "Inventory transaction helper", Model: "gpt-5.5", Entrypoint: "cli",
		CWD: checkoutPath(h, "harbor-api"), Branch: "main", TmuxSocket: h.tmuxSocketPath(), TmuxConsole: true, TerminalKind: protocol.TerminalTmux,
		State: protocol.StateWorking, StateSource: protocol.SourceRollout, StateAt: now.UnixMilli(), StartedAt: now.UnixMilli(), LastActivityAt: now.UnixMilli(),
	}, minuteT: minuteOf(now)}
	h.source.mu.Unlock()
	// Coordinator requests obey ground stop, so the queued launch stays held.
	var queued protocol.LabLaunchReply
	launchCtx, cancelLaunch := context.WithTimeout(ctx, 30*time.Second)
	defer cancelLaunch()
	if err := d.call(launchCtx, coordinator, actor.CallLaunch, protocol.LabLaunch{
		Machine: "kepler", Project: "quill", Provider: protocol.ProviderCodex, IssueRef: "Q-9",
		Queue: true, TTL: "30m", Prompt: "Add the versioned docs switcher.",
	}, &queued); err != nil {
		return err
	}
	if !queued.Queued {
		return fmt.Errorf("the Quill launch did not queue")
	}
	// Pausing is idempotent. Startup writes can briefly occupy SQLite's writer.
	deadline = time.Now().Add(30 * time.Second)
	for {
		err := owner.call(ctx, http.MethodPost, "/v1/projects/"+d.projectID("quill")+"/pause", map[string]any{}, nil)
		if err == nil {
			break
		}
		if !strings.Contains(err.Error(), "503 Service Unavailable") || time.Now().After(deadline) {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(200 * time.Millisecond):
		}
	}
	return owner.call(ctx, http.MethodPost, "/v1/notifications/destinations", map[string]any{
		"label": "Demo alerts", "provider": "webhook", "enabled": false, "primary": true,
		"credentials": map[string]string{"url": "https://example.com/codeatc-alerts", "signing_secret": strings.Repeat("demo", 8)},
	}, nil)
}
