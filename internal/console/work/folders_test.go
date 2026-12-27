package work_test

import (
	"context"
	"encoding/json"
	"net/http"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/bkuberek/codeatc/internal/console/work"
	labdwork "github.com/bkuberek/codeatc/internal/daemon/work"
	"github.com/bkuberek/codeatc/internal/protocol"
)

// folderRelay waits for a folder relay in the machine's desired state and answers it as atcd does: what is at the
// path, then exit.
func (m *atcd) folderRelay(ctx context.Context, home string) {
	m.r.t.Helper()
	var item protocol.RelayItem
	eventually(m.r.t, "a folder relay in desired state", func() bool {
		d, err := m.client.Desired(m.r.t.Context(), m.epoch, 0)
		if err != nil {
			m.r.t.Fatal(err)
		}
		for _, rel := range d.Relays {
			if rel.Kind == protocol.RelayFolder {
				item = rel
				return true
			}
		}
		return false
	})
	conn, err := m.client.DialRelay(ctx, m.epoch, item.RelayID)
	if err != nil {
		m.r.t.Fatal(err)
	}
	defer func() { _ = conn.CloseNow() }()
	for _, frame := range []protocol.Frame{labdwork.CheckFolder(item.Folder.Path, home, runtime.GOOS), protocol.NewExit(protocol.ExitDetached, "one read")} {
		data, err := protocol.EncodeFrame(frame)
		if err != nil {
			m.r.t.Fatal(err)
		}
		if err := conn.Write(ctx, websocket.MessageText, data); err != nil {
			m.r.t.Fatal(err)
		}
	}
	_ = conn.Close(websocket.StatusNormalClosure, "")
}

// Check asks every machine where the folder has a path, at once: a Git checkout answers with its branch and its remote
// without the token, a machine whose atcd has no folders is told to upgrade, and nothing is stored.
func TestCheckAFolder(t *testing.T) {
	// A live tracker deadline must not apply to folder checks.
	r := newRig(t, work.WithReadWait(time.Nanosecond))
	alpha := r.machine("alpha", protocol.FeatureWork, protocol.FeatureFolders)
	beta := r.machine("beta", protocol.FeatureWork)
	home := t.TempDir()
	notes := filepath.Join(home, "notes")
	write(t, filepath.Join(notes, ".git", "HEAD"), "ref: refs/heads/main\n")
	write(t, filepath.Join(notes, ".git", "config"), "[remote \"origin\"]\n\turl = https://ghp_token@github.com/me/notes.git\n")
	r.project(alpha, t.TempDir())
	if status, body := r.do(http.MethodPost, "/v1/projects/demo/folders", map[string]any{"slug": "notes", "name": "Notes",
		"paths": map[string]string{alpha.id: notes, beta.id: "/srv/notes"}}); status != http.StatusCreated {
		t.Fatalf("folder = %d %s", status, body)
	}

	type result struct {
		status int
		body   string
	}
	results := make(chan result, 1)
	go func() {
		status, body := r.do(http.MethodPost, "/v1/projects/demo/folders/notes/check", nil)
		results <- result{status, body}
	}()
	alpha.folderRelay(t.Context(), home)
	var got result
	select {
	case got = <-results:
	case <-time.After(10 * time.Second):
		t.Fatal("no answer to Check")
	}
	var answer struct {
		Checks []work.FolderCheckView `json:"checks"`
	}
	if got.status != http.StatusOK || json.Unmarshal([]byte(got.body), &answer) != nil || len(answer.Checks) != 2 {
		t.Fatalf("check = %d %s", got.status, got.body)
	}
	a, b := answer.Checks[0], answer.Checks[1]
	if a.Machine != "alpha" || a.Status != work.FolderOK || a.Git == nil || a.Git.Branch != "main" || a.Git.Remote != "https://github.com/me/notes.git" {
		t.Errorf("alpha = %+v %+v", a, a.Git)
	}
	if strings.Contains(got.body, "ghp_token") {
		t.Error("the remote's token reached the console's answer")
	}
	if b.Machine != "beta" || b.Status != work.FolderUnsupported {
		t.Errorf("beta = %+v", b)
	}
}

// A files tracker rooted in a folder reads the task files in the folder's path on the tracker machine.
func TestATrackerRootedInAFolder(t *testing.T) {
	r := newRig(t)
	m := r.machine("alpha", protocol.FeatureWork, protocol.FeatureFolders)
	notes := t.TempDir()
	write(t, filepath.Join(notes, "tasks", "T1.md"), "# A task in the notes\n\nStatus: ready\n")
	r.project(m, t.TempDir())
	if status, body := r.do(http.MethodPost, "/v1/projects/demo/folders", map[string]any{"slug": "notes", "name": "Notes",
		"paths": map[string]string{m.id: notes}}); status != http.StatusCreated {
		t.Fatalf("folder = %d %s", status, body)
	}
	type result struct {
		status int
		body   string
	}
	results := make(chan result, 1)
	go func() {
		status, out := r.do(http.MethodPost, "/v1/projects/demo/work/test", map[string]any{"tracker_kind": "files", "tracker_ref": "tasks/*.md",
			"tracker_config": map[string]any{"root": "notes"}, "tracker_machine_id": m.id})
		results <- result{status, out}
	}()
	var item protocol.RelayItem
	eventually(t, "a work relay", func() bool {
		relays := m.workRelays()
		if len(relays) > 0 {
			item = relays[0]
		}
		return len(relays) > 0
	})
	if item.Work.CheckoutPath != notes {
		t.Fatalf("the read's root = %s, want the folder %s", item.Work.CheckoutPath, notes)
	}
	<-m.serve(t.Context())
	got := <-results
	var res work.TestResult
	if got.status != http.StatusOK || json.Unmarshal([]byte(got.body), &res) != nil || !res.OK || res.Total != 1 {
		t.Fatalf("test = %d %s", got.status, got.body)
	}
}
