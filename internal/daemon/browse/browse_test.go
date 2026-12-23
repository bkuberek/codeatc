package browse_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/bkuberek/codeatc/internal/daemon/attachpath"
	"github.com/bkuberek/codeatc/internal/daemon/browse"
	"github.com/bkuberek/codeatc/internal/protocol"
)

func write(t *testing.T, p, text string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
}

func git(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir, "-c", "user.name=t", "-c", "user.email=t@example.com", "-c", "init.defaultBranch=main"}, args...)...)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
}

// A checkout with two worktrees made by Git, one of them removed by hand, and an admin directory whose worktree's
// .git file names another checkout.
func checkoutWithWorktrees(t *testing.T) (home, checkout string) {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not installed")
	}
	home = t.TempDir()
	checkout = filepath.Join(home, "development", "demo")
	write(t, filepath.Join(checkout, "README.md"), "# Demo\n")
	git(t, checkout, "init", "-q")
	git(t, checkout, "add", ".")
	git(t, checkout, "commit", "-q", "-m", "init")
	wt := filepath.Join(home, "development", ".worktrees", "demo", "demo")
	git(t, checkout, "worktree", "add", "-q", "-b", "feature-a", filepath.Join(wt, "lane-a"))
	git(t, checkout, "worktree", "add", "-q", "-b", "feature-b", filepath.Join(wt, "lane-b"))
	write(t, filepath.Join(wt, "lane-a", "notes.md"), "# Notes\n")
	if err := os.RemoveAll(filepath.Join(wt, "lane-b")); err != nil {
		t.Fatal(err)
	}
	// An admin entry whose worktree's .git file points at another checkout's admin directory.
	other := filepath.Join(home, "elsewhere")
	write(t, filepath.Join(other, ".git"), "gitdir: "+filepath.Join(home, "other-repo", ".git", "worktrees", "x")+"\n")
	write(t, filepath.Join(checkout, ".git", "worktrees", "stray", "gitdir"), filepath.Join(other, ".git")+"\n")
	return home, checkout
}

func TestWorktreesComeFromGitsOwnFiles(t *testing.T) {
	_, checkout := checkoutWithWorktrees(t)
	// atcd runs no git: a git on the PATH that fails would show if it did.
	fake := t.TempDir()
	write(t, filepath.Join(fake, "git"), "#!/bin/sh\necho git was run >&2\nexit 1\n")
	if err := os.Chmod(filepath.Join(fake, "git"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", fake)

	got := browse.Worktrees(checkout)
	if len(got) != 2 {
		t.Fatalf("worktrees = %+v", got)
	}
	a, b := got[0], got[1]
	if a.Name != "lane-a" || !a.Exists || a.Branch != "feature-a" || !strings.HasSuffix(a.Path, filepath.Join("demo", "lane-a")) {
		t.Errorf("lane-a = %+v", a)
	}
	if b.Name != "lane-b" || b.Exists || b.Branch != "" {
		t.Errorf("a removed worktree = %+v", b)
	}
	// A worktree has no worktrees of its own.
	if wts := browse.Worktrees(a.Path); len(wts) != 0 {
		t.Errorf("a worktree lists %v", wts)
	}
}

// relay serves a project on one end of a socket and returns the console's end.
func relay(t *testing.T, p browse.Project) *websocket.Conn {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		conn.SetReadLimit(protocol.MaxRelayMessageBytes)
		browse.Serve(r.Context(), conn, p)
	}))
	t.Cleanup(srv.Close)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	t.Cleanup(cancel)
	conn, resp, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(srv.URL, "http"), nil)
	if err != nil {
		t.Fatal(err)
	}
	if resp != nil && resp.Body != nil {
		_ = resp.Body.Close()
	}
	conn.SetReadLimit(protocol.MaxRelayMessageBytes)
	t.Cleanup(func() { _ = conn.CloseNow() })
	return conn
}

func ask(t *testing.T, conn *websocket.Conn, f protocol.Frame) {
	t.Helper()
	data, err := protocol.EncodeFrame(f)
	if err != nil {
		t.Fatal(err)
	}
	if err := conn.Write(context.Background(), websocket.MessageText, data); err != nil {
		t.Fatal(err)
	}
}

func next(t *testing.T, conn *websocket.Conn) protocol.Frame {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_, data, err := conn.Read(ctx)
	if err != nil {
		t.Fatal(err)
	}
	f, err := protocol.DecodeDaemonFrame(data)
	if err != nil {
		t.Fatal(err)
	}
	return f
}

func TestARelayAnswersFromTheRegistryOnly(t *testing.T) {
	home, checkout := checkoutWithWorktrees(t)
	notes := filepath.Join(home, "notes")
	write(t, filepath.Join(notes, "index.md"), "# Index\n")
	big := bytes.Repeat([]byte("0123456789abcdef"), (protocol.FileChunkBytes*2+100)/16)
	write(t, filepath.Join(checkout, "big.txt"), string(big))
	write(t, filepath.Join(home, "secret.md"), "# not a root\n")
	project := protocol.NewULID()
	registry := []protocol.ProjectRef{{
		ID: project, Slug: "demo",
		Repositories: []protocol.RepositoryRef{{Slug: "demo", CheckoutPath: checkout}},
		Folders:      []protocol.FolderPlace{{ID: protocol.NewULID(), Slug: "notes", Path: notes, Access: protocol.FolderAccessRead}},
	}, {
		ID: protocol.NewULID(), Slug: "other", Repositories: []protocol.RepositoryRef{{Slug: "home", CheckoutPath: home}},
	}}
	rules := attachpath.Rules{Home: home, GOOS: runtime.GOOS}
	conn := relay(t, browse.Project{ID: project, Registry: func() []protocol.ProjectRef { return registry }, Rules: rules})

	ask(t, conn, protocol.NewRoots("r1"))
	roots, ok := next(t, conn).(protocol.RootsResult)
	if !ok || len(roots.Roots) != 2 || roots.Roots[0].Slug != "demo" || roots.Roots[1].Slug != "notes" {
		t.Fatalf("roots = %+v", roots)
	}
	if r := roots.Roots[0]; !r.Exists || r.Branch != "main" || len(r.Worktrees) != 2 || r.Kind != protocol.RootRepository {
		t.Errorf("the checkout = %+v", r)
	}

	ask(t, conn, protocol.NewList("r2", "demo", "lane-a", "", ""))
	list, ok := next(t, conn).(protocol.ListResult)
	if !ok || list.ReqID != "r2" || len(list.Entries) != 2 {
		t.Fatalf("the worktree's listing = %+v", list)
	}

	// Another project's root, a removed worktree, a stray one and a folder's worktree are all root_missing.
	for i, f := range []protocol.Frame{
		protocol.NewList("m1", "home", "", "", ""),
		protocol.NewList("m2", "demo", "lane-b", "", ""),
		protocol.NewList("gamma", "demo", "stray", "", ""),
		protocol.NewRead("m4", "notes", "lane-a", "index.md", 1024),
	} {
		ask(t, conn, f)
		got, ok := next(t, conn).(protocol.ErrorFrame)
		if !ok || got.Code != protocol.FilesErrRootMissing {
			t.Errorf("request %d = %+v", i, got)
		}
	}

	ask(t, conn, protocol.NewRead("r3", "demo", "", "big.txt", protocol.MaxBrowseFileBytes))
	head, ok := next(t, conn).(protocol.FileHead)
	if !ok || head.Size != int64(len(big)) || head.Media != protocol.MediaPlainText || head.Name != "big.txt" {
		t.Fatalf("head = %+v", head)
	}
	var got []byte
	for seq := 0; ; seq++ {
		chunk, ok := next(t, conn).(protocol.FileChunk)
		if !ok || chunk.Seq != seq || chunk.ReqID != "r3" {
			t.Fatalf("chunk %d = %+v", seq, chunk)
		}
		got = append(got, chunk.Data...)
		if chunk.Last {
			break
		}
	}
	sum := sha256.Sum256(got)
	if !bytes.Equal(got, big) || hex.EncodeToString(sum[:]) != head.SHA256 {
		t.Error("the chunks do not make the file the head hashed")
	}

	ask(t, conn, protocol.NewRead("r4", "notes", "", "index.md", 1024))
	if h, ok := next(t, conn).(protocol.FileHead); !ok || h.Media != protocol.MediaMarkdown {
		t.Fatalf("a folder's file = %+v", h)
	}
	if c, ok := next(t, conn).(protocol.FileChunk); !ok || string(c.Data) != "# Index\n" || !c.Last {
		t.Fatalf("a folder's file = %+v", c)
	}
}

// A relay carries two requests at once: a third, while both still run, is refused as busy and not queued.
func TestARelayRefusesAThirdRequestInFlight(t *testing.T) {
	home := t.TempDir()
	write(t, filepath.Join(home, "a.md"), "# A\n")
	project := protocol.NewULID()
	registry := []protocol.ProjectRef{{ID: project, Slug: "demo", Folders: []protocol.FolderPlace{{ID: protocol.NewULID(), Slug: "notes", Path: home, Access: protocol.FolderAccessRead}}}}
	entered := make(chan struct{}, 3)
	release := make(chan struct{})
	slow := func() []protocol.ProjectRef {
		entered <- struct{}{}
		<-release
		return registry
	}
	conn := relay(t, browse.Project{ID: project, Registry: slow, Rules: attachpath.Rules{GOOS: runtime.GOOS}})
	ask(t, conn, protocol.NewList("q1", "notes", "", "", ""))
	ask(t, conn, protocol.NewList("q2", "notes", "", "", ""))
	<-entered
	<-entered
	ask(t, conn, protocol.NewList("q3", "notes", "", "", ""))
	busy, ok := next(t, conn).(protocol.ErrorFrame)
	if !ok || busy.ReqID != "q3" || busy.Code != protocol.CodeBusy {
		t.Fatalf("the third request = %+v", busy)
	}
	close(release)
	got := map[string]bool{}
	for range 2 {
		if l, ok := next(t, conn).(protocol.ListResult); ok {
			got[l.ReqID] = true
		}
	}
	if !got["q1"] || !got["q2"] {
		t.Errorf("the first two answered %v", got)
	}
}
