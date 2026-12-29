package integration

import (
	"bytes"
	"context"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bkuberek/codeatc/internal/console/messaging"
	cterm "github.com/bkuberek/codeatc/internal/console/terminal"
	"github.com/bkuberek/codeatc/internal/daemon"
	dterm "github.com/bkuberek/codeatc/internal/daemon/terminal"
	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/store"
	"github.com/bkuberek/codeatc/internal/tmux"
	"github.com/bkuberek/codeatc/internal/tmuxtest"
)

// The owner drops a photo and a note on a machine terminal's page (terminal.md, "Files from the browser"): the
// browser uploads them, asks for a delivery, the machine's real atcd fetches them over its link into its uploads
// directory, and types their paths at the shell's prompt without Enter, on a real tmux server. The delivery settles
// as delivered, its events name no file, and a repeat of the request makes no second delivery.
func TestFilesFromTheTerminalPageAreTypedAtTheShellPrompt(t *testing.T) {
	o := terminalOwnerWith(t, cterm.New(), messaging.New())
	dir, err := os.MkdirTemp("/tmp", "termfiles-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	t.Setenv("HOME", dir)
	paths := daemon.PathsIn(filepath.Join(dir, "atcd"))
	timing := daemon.Timing{Scale: labdScale}
	join, err := daemon.Join(t.Context(), daemon.JoinOptions{JoinString: o.joinString("gamma"), Name: "gamma", Paths: paths, Version: "test", Timing: timing})
	if err != nil {
		t.Fatal(err)
	}
	socket := "test-" + protocol.NewULID()
	tmuxtest.Own(t, tmuxtest.Socket("", socket))
	server, err := tmux.NewConsole(tmux.Options{SocketName: socket})
	if err != nil {
		t.Fatal(err)
	}

	shell := filepath.Join(dir, "login")
	if err := os.WriteFile(shell, []byte("#!/bin/sh\necho shell-ready\nexec /bin/sh -i\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	handler := dterm.New(dterm.Config{Home: dir, SocketName: socket, Scopes: tmuxtest.NoScopes{}, Run: func(_ context.Context, name string, _ ...string) ([]byte, error) {
		switch name {
		case "getent":
			return []byte("test:x:1:1::/tmp:" + shell), nil
		case "dscl":
			return []byte("UserShell: " + shell), nil
		}
		return nil, nil
	}})
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() {
		done <- daemon.Run(ctx, daemon.Config{Paths: paths, Handler: handler, OTLPAddr: "off", Timing: timing, Sampler: wellSampler{}, Prober: tools(t), Wake: make(chan struct{})})
	}()
	worker := &atcd{t: t, cancel: cancel, done: done}
	t.Cleanup(func() { _ = worker.Stop() })
	eventually(t, "reachable daemon", func() bool { return o.machine(join.MachineID).Reachable })
	var opened struct{ Terminal store.Terminal }
	o.do(http.MethodPost, "/v1/machines/gamma/terminals", map[string]string{"cwd": dir}, &opened)
	term := "/v1/terminals/" + opened.Terminal.ID
	eventually(t, "open terminal", func() bool { o.do(http.MethodGet, term, nil, &opened); return opened.Terminal.State == "open" })
	name := "term-" + strings.ToLower(opened.Terminal.ID)
	screen := func() string {
		text, _ := server.Capture(ctx, name)
		return strings.ReplaceAll(text, "\n", "")
	}
	eventually(t, "the shell", func() bool { return strings.Contains(screen(), "shell-ready") })

	shot := o.upload("IMG 0042.png", photo)
	note := o.upload("notes.md", []byte("# What to look at\n"))
	id := protocol.NewULID()
	body := map[string]any{"id": id, "attachments": []string{shot.ID, note.ID}}
	var got struct {
		Delivery struct {
			store.FileDelivery
			Expired bool `json:"expired"`
		} `json:"delivery"`
	}
	answer, err := o.try(http.MethodPost, term+"/files", body)
	if err != nil || answer.status != http.StatusAccepted {
		t.Fatalf("the delivery = %d %s %v", answer.status, answer.body, err)
	}
	eventually(t, "the delivery to settle", func() bool {
		o.do(http.MethodGet, "/v1/file-deliveries/"+id, nil, &got)
		return got.Delivery.State != protocol.DeliveryPending
	})
	if got.Delivery.State != protocol.DeliveryDelivered || got.Delivery.FileCount != 2 || got.Delivery.Machine != "gamma" || got.Delivery.Expired {
		t.Fatalf("the delivery = %+v", got.Delivery)
	}
	uploads := filepath.Join(paths.Dir, "uploads", id)
	want := "'" + filepath.Join(uploads, "IMG 0042.png") + "' " + filepath.Join(uploads, "notes.md")
	eventually(t, "the paths at the prompt", func() bool { return strings.Contains(screen(), want) })
	if b, err := os.ReadFile(filepath.Join(uploads, "IMG 0042.png")); err != nil || !bytes.Equal(b, photo) {
		t.Errorf("the photo on the machine: %v", err)
	}

	// A repeat of the request answers the same delivery and makes no other.
	if again, err := o.try(http.MethodPost, term+"/files", body); err != nil || again.status != http.StatusOK {
		t.Errorf("a repeat = %d %s %v", again.status, again.body, err)
	}
	var events struct{ Events []store.Event }
	o.do(http.MethodGet, "/v1/events?subject_kind=terminal&subject_id="+opened.Terminal.ID, nil, &events)
	var types []string
	for _, e := range events.Events {
		types = append(types, e.Type)
		if strings.HasPrefix(e.Type, "terminal.files_") && (bytes.Contains(e.Data, []byte("IMG")) || bytes.Contains(e.Data, []byte("uploads"))) {
			t.Errorf("%s names a file: %s", e.Type, e.Data)
		}
	}
	if !strings.Contains(strings.Join(types, ","), "terminal.files_requested,terminal.files_delivered") {
		t.Errorf("the terminal's events = %v", types)
	}
	// The files cannot be given again: the uploads are the delivery's.
	if again, _ := o.try(http.MethodPost, term+"/files", map[string]any{"id": protocol.NewULID(), "attachments": []string{shot.ID}}); again.status != http.StatusBadRequest {
		t.Errorf("a delivered upload again = %d %s", again.status, again.body)
	}
}
