package integration

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/bkuberek/codeatc/internal/console"
	cterm "github.com/bkuberek/codeatc/internal/console/terminal"
	"github.com/bkuberek/codeatc/internal/daemon"
	dterm "github.com/bkuberek/codeatc/internal/daemon/terminal"
	"github.com/bkuberek/codeatc/internal/discovery"
	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/store"
	"github.com/bkuberek/codeatc/internal/store/storetest"
	"github.com/bkuberek/codeatc/internal/tmux"
	"github.com/bkuberek/codeatc/internal/tmuxtest"
)

func TestAgentInsideMachineTerminalIsObserved(t *testing.T) {
	env := newTmuxEnv(t)
	home := t.TempDir()
	t.Setenv("HOME", home)
	id := protocol.NewULID()
	name := "term-" + strings.ToLower(id)
	env.run("new-session", "-d", "-s", name, "/bin/sh", "-i", ";", "set-option", "-t", name+":", "@lab_terminal", id)
	pid, err := strconv.Atoi(env.output("display-message", "-p", "-t", name+":", "#{pane_pid}"))
	if err != nil {
		t.Fatal(err)
	}
	scope := newScope()
	scope.pids = []int{pid}
	engine, err := discovery.New(discovery.Config{Home: home, Procs: scope, TmuxTmpDir: env.base, UID: env.uid, Scale: discoveryScale})
	if err != nil {
		t.Fatal(err)
	}
	engine.Step(t.Context())
	if len(engine.Snapshot().Rows) != 0 {
		t.Fatal("shell reported as agent")
	}
	env.run("send-keys", "-t", name+":", fakeAgentEnv+"=1 "+env.copyExecutable("claude"), "Enter")
	eventually(t, "observed agent in the shell", func() bool {
		engine.Step(t.Context())
		rows := engine.Snapshot().Rows
		return len(rows) == 1 && rows[0].Kind == protocol.KindObserved && strings.HasPrefix(rows[0].TmuxTarget, name+":")
	})
}

func terminalOwner(t *testing.T) *owner {
	t.Helper()
	return terminalOwnerWith(t, cterm.New())
}

// terminalOwnerWith is the owner of a console with the modules given.
func terminalOwnerWith(t *testing.T, modules ...console.Module) *owner {
	t.Helper()
	st := storetest.New(t)
	server := httptest.NewUnstartedServer(nil)
	addr := server.Listener.Addr().String()
	dataDir := t.TempDir()
	cfg, err := console.LoadConfig(func(key string) string {
		return map[string]string{console.EnvDatabaseURL: "postgres://atc_tower@localhost/atc_tower", console.EnvOwnerTokenHash: protocol.Digest(ownerToken), console.EnvOwnerLogin: ownerLogin, console.EnvBaseURL: "http://" + addr, console.EnvDataDir: dataDir}[key]
	})
	if err != nil {
		t.Fatal(err)
	}
	con, err := console.New(cfg, st, console.WithModules(modules...), console.WithWatchPoll(20*time.Millisecond))
	if err != nil {
		t.Fatal(err)
	}
	server.Config.Handler = con.Handler()
	server.Start()
	t.Cleanup(server.Close)
	t.Cleanup(con.Close)
	return newOwner(t, &consoleProc{addr: addr})
}

func TestMachineTerminalOverRelay(t *testing.T) {
	o := terminalOwner(t)
	dir, err := os.MkdirTemp("/tmp", "terminal-")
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
	if err := os.WriteFile(shell, []byte("#!/bin/sh\necho shell-ready\nexec /bin/sh -i\n"), 0700); err != nil {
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
	probe := tools(t)
	go func() {
		done <- daemon.Run(ctx, daemon.Config{Paths: paths, Handler: handler, OTLPAddr: "off", Timing: timing, Sampler: wellSampler{}, Prober: probe, Wake: make(chan struct{})})
	}()
	worker := &atcd{t: t, cancel: cancel, done: done}
	t.Cleanup(func() { _ = worker.Stop() })
	eventually(t, "reachable daemon", func() bool { return o.machine(join.MachineID).Reachable })
	var response struct{ Terminal store.Terminal }
	o.do("POST", "/v1/machines/gamma/terminals", map[string]string{"cwd": dir}, &response)
	path := "/v1/terminals/" + response.Terminal.ID
	eventually(t, "open terminal", func() bool { o.do("GET", path, nil, &response); return response.Terminal.State == "open" })
	dial := func(ro string) *websocket.Conn {
		headers := http.Header{}
		headers.Set("Origin", o.base)
		headers.Set("Cookie", o.cookie.Name+"="+o.cookie.Value)
		headers.Set(console.HeaderTailscaleLogin, ownerLogin)
		conn, resp, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(o.base, "http")+path+"/attach?cols=90&rows=30&read_only="+ro, &websocket.DialOptions{HTTPHeader: headers, Subprotocols: []string{protocol.SubprotocolAttach}})
		if err != nil {
			if resp != nil {
				_ = resp.Body.Close()
			}
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = conn.CloseNow() })
		return conn
	}
	read := func(conn *websocket.Conn, want string) {
		deadline, stop := context.WithTimeout(ctx, 10*time.Second)
		defer stop()
		var b strings.Builder
		for !strings.Contains(b.String(), want) {
			_, data, err := conn.Read(deadline)
			if err != nil {
				t.Fatalf("waiting for %s: %v", want, err)
			}
			b.Write(data)
		}
	}
	write := func(conn *websocket.Conn, kind websocket.MessageType, msg string) {
		if err := conn.Write(ctx, kind, []byte(msg)); err != nil {
			t.Fatal(err)
		}
	}
	rw := dial("0")
	read(rw, "shell-ready")
	write(rw, websocket.MessageText, `{"type":"resize","cols":112,"rows":35}`)
	eventually(t, "resize", func() bool {
		cols, rows, err := server.WindowSize(ctx, "term-"+strings.ToLower(response.Terminal.ID))
		return err == nil && cols == 112 && rows == 35
	})
	ro := dial("1")
	read(ro, "shell-ready")
	write(ro, websocket.MessageBinary, "touch forbidden\r")
	write(rw, websocket.MessageBinary, "echo $((123*321))\r")
	read(rw, "39483")
	read(ro, "39483")
	if _, err := os.Stat(filepath.Join(dir, "forbidden")); !os.IsNotExist(err) {
		t.Fatal("read-only input reached the shell")
	}
	o.do("POST", path+"/close", struct{}{}, nil)
	eventually(t, "closed terminal", func() bool { o.do("GET", path, nil, &response); return response.Terminal.State == "closed" })
}
