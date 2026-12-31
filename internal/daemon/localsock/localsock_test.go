package localsock_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/creack/pty"
	"golang.org/x/sys/unix"

	"github.com/bkuberek/codeatc/internal/daemon/localsock"
	"github.com/bkuberek/codeatc/internal/localapi"
	"github.com/bkuberek/codeatc/internal/protocol"
)

const (
	helperEnv = "LOCALSOCK_TEST_HELPER"
	pathEnv   = "LOCALSOCK_TEST_SOCKET"
)

// TestMain turns the test binary into the helper processes of the tests that need a real client process:
// the kernel reports the peer's PID, so the peer has to be a process of its own.
func TestMain(m *testing.M) {
	switch os.Getenv(helperEnv) {
	case "":
		os.Exit(m.Run())
	case "client":
		os.Exit(runClient())
	case "agent":
		os.Exit(runAgent())
	}
}

// runClient connects to the socket, asks who it is, and prints the answer.
func runClient() int {
	client := localapi.NewClient(os.Getenv(pathEnv))
	var answer json.RawMessage
	if err := client.Call(context.Background(), http.MethodGet, "/who", nil, &answer); err != nil {
		_, _ = os.Stderr.WriteString(err.Error() + "\n")
		return 1
	}
	_, _ = os.Stdout.Write(answer)
	return 0
}

// runAgent waits for a line on its standard input, and then runs a client as its child.
func runAgent() int {
	buf := make([]byte, 1)
	if _, err := os.Stdin.Read(buf); err != nil {
		return 1
	}
	child := exec.Command(os.Args[0])
	child.Env = append(os.Environ(), helperEnv+"=client")
	child.Stdout, child.Stderr = os.Stdout, os.Stderr
	if err := child.Run(); err != nil {
		return 1
	}
	return 0
}

// shortDir returns a directory whose path leaves room for a socket name: macOS limits a socket path to 104 bytes,
// and t.TempDir includes the test's name.
func shortDir(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "ls")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	if err := os.Chmod(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	return dir
}

// serve starts a server on a fresh socket and returns its path.
func serve(t *testing.T, handler http.Handler, options ...localsock.Option) string {
	t.Helper()
	path := filepath.Join(shortDir(t), localapi.SocketFile)
	server, err := localsock.Listen(path, options...)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- server.Serve(ctx, handler) }()
	t.Cleanup(func() {
		cancel()
		if err := <-done; err != nil {
			t.Errorf("serve ended with %v", err)
		}
	})
	return path
}

// helper starts the test binary in a role against a socket.
func helper(role, socket string) *exec.Cmd {
	cmd := exec.Command(os.Args[0])
	cmd.Env = append(os.Environ(), helperEnv+"="+role, pathEnv+"="+socket)
	return cmd
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", protocol.MediaJSON)
	_ = json.NewEncoder(w).Encode(v)
}

func TestSocketIsPrivateInAPrivateDirectory(t *testing.T) {
	path := serve(t, http.NotFoundHandler())
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 || info.Mode()&os.ModeSocket == 0 {
		t.Fatalf("socket is %v, want a 0600 socket", info.Mode())
	}
	dirInfo, err := os.Stat(filepath.Dir(path))
	if err != nil || dirInfo.Mode().Perm() != 0o700 {
		t.Fatalf("directory is %v (%v), want 0700", dirInfo.Mode().Perm(), err)
	}
}

func TestListenRefusesADirectoryOthersCanEnter(t *testing.T) {
	dir := shortDir(t)
	if err := os.Chmod(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	_, err := localsock.Listen(filepath.Join(dir, localapi.SocketFile))
	if err == nil || !strings.Contains(err.Error(), "0700") {
		t.Fatalf("a world-readable directory gave %v", err)
	}
}

func TestListenRefusesATooLongPath(t *testing.T) {
	long := filepath.Join(shortDir(t), strings.Repeat("d", 120), localapi.SocketFile)
	_, err := localsock.Listen(long)
	if err == nil || !strings.Contains(err.Error(), "shorter state directory") {
		t.Fatalf("a path of %d bytes gave %v", len(long), err)
	}
}

func TestListenReplacesAStaleSocketAndKeepsAnyOtherFile(t *testing.T) {
	dir := shortDir(t)
	path := filepath.Join(dir, localapi.SocketFile)
	stale, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	// A listener that is closed without its cleanup leaves the file, as a killed atcd does.
	stale.(*net.UnixListener).SetUnlinkOnClose(false)
	_ = stale.Close()
	if _, err := os.Lstat(path); err != nil {
		t.Fatalf("the stale socket is not there: %v", err)
	}
	server, err := localsock.Listen(path)
	if err != nil {
		t.Fatalf("a stale socket was not replaced: %v", err)
	}
	_ = server.Close()

	other := filepath.Join(dir, "other.sock")
	if err := os.WriteFile(other, []byte("precious"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := localsock.Listen(other); err == nil || !strings.Contains(err.Error(), "no socket") {
		t.Fatalf("a regular file at the socket path gave %v", err)
	}
	if data, _ := os.ReadFile(other); string(data) != "precious" {
		t.Fatal("a file that is no socket was removed")
	}
}

func TestSocketIsRemovedWhenTheServerStops(t *testing.T) {
	path := filepath.Join(shortDir(t), localapi.SocketFile)
	server, err := localsock.Listen(path)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- server.Serve(ctx, http.NotFoundHandler()) }()
	cancel()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the socket file stays after shutdown: %v", err)
	}
}

func TestPeerCredentialsNameTheConnectingProcess(t *testing.T) {
	path := serve(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		peer, ok := localsock.PeerFrom(r.Context())
		if !ok {
			http.Error(w, "no peer", http.StatusInternalServerError)
			return
		}
		writeJSON(w, map[string]int{"pid": peer.PID, "uid": peer.UID})
	}))
	cmd := helper("client", path)
	var out strings.Builder
	cmd.Stdout = &out
	if err := cmd.Run(); err != nil {
		t.Fatalf("client: %v", err)
	}
	var got map[string]int
	if err := json.Unmarshal([]byte(out.String()), &got); err != nil {
		t.Fatal(err)
	}
	if got["pid"] != cmd.ProcessState.Pid() {
		t.Fatalf("the server saw pid %d, the client was %d", got["pid"], cmd.ProcessState.Pid())
	}
	if got["uid"] != os.Getuid() {
		t.Fatalf("the server saw uid %d, want %d", got["uid"], os.Getuid())
	}
}

// procsCaller resolves the caller of a request with the real process table.
func procsCaller(rows func() []protocol.SessionRow) http.Handler {
	resolver := &localsock.Resolver{Procs: localsock.SystemProcs(), Sessions: rows}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		peer, _ := localsock.PeerFrom(r.Context())
		writeJSON(w, resolver.Resolve(peer))
	})
}

func decodeCaller(t *testing.T, out string) localapi.Caller {
	t.Helper()
	var caller localapi.Caller
	if err := json.Unmarshal([]byte(out), &caller); err != nil {
		t.Fatalf("answer %q: %v", out, err)
	}
	return caller
}

func TestWalkFindsTheSessionOfAnAncestor(t *testing.T) {
	var rows atomic.Pointer[[]protocol.SessionRow]
	path := serve(t, procsCaller(func() []protocol.SessionRow {
		if got := rows.Load(); got != nil {
			return *got
		}
		return nil
	}))

	// The agent is the session. The client it spawns is its grandchild in the sense of the walk: the peer
	// is the client, and its parent is the agent.
	agent := helper("agent", path)
	stdin, err := agent.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	var out strings.Builder
	agent.Stdout = &out
	if err := agent.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = agent.Process.Kill() })

	info, err := localsock.SystemProcs().Read(agent.Process.Pid)
	if err != nil {
		t.Fatal(err)
	}
	lane := protocol.NewULID()
	rows.Store(&[]protocol.SessionRow{{
		LaneID: protocol.NullString(lane), Generation: 3, Provider: protocol.ProviderClaude, Kind: protocol.KindObserved,
		PID: agent.Process.Pid, ProcessStartedAt: info.StartedAtMs, State: protocol.StateIdle, StateAt: 1,
	}})
	if _, err := stdin.Write([]byte("g")); err != nil {
		t.Fatal(err)
	}
	if err := agent.Wait(); err != nil {
		t.Fatalf("agent: %v", err)
	}
	got := decodeCaller(t, out.String())
	if got.Kind != localapi.CallerSession || got.LaneID != lane || got.Generation != 3 || got.SessionPID != agent.Process.Pid {
		t.Fatalf("caller = %+v, want the session of the agent", got)
	}
	if got.PID == agent.Process.Pid {
		t.Fatal("the peer should be the client, not the agent")
	}
}

func TestCallerWithATerminalAndNoSessionIsTheOwner(t *testing.T) {
	path := serve(t, procsCaller(func() []protocol.SessionRow { return nil }))
	cmd := helper("client", path)
	terminal, err := pty.Start(cmd)
	if err != nil {
		t.Skipf("no pseudo-terminal here: %v", err)
	}
	defer terminal.Close()
	out, _ := io.ReadAll(terminal) // a pty reads EIO at its end on Linux; the text before it is what counts
	if err := cmd.Wait(); err != nil {
		t.Fatalf("client: %v (%s)", err, out)
	}
	got := decodeCaller(t, string(out))
	if got.Kind != localapi.CallerOwner {
		t.Fatalf("caller = %+v, want the owner", got)
	}
}

func TestCallerWithNoTerminalAndNoSessionIsRefused(t *testing.T) {
	path := serve(t, procsCaller(func() []protocol.SessionRow { return nil }))
	cmd := helper("client", path)
	cmd.SysProcAttr = detached()
	var out strings.Builder
	cmd.Stdout = &out
	if err := cmd.Run(); err != nil {
		t.Fatalf("client: %v", err)
	}
	got := decodeCaller(t, out.String())
	if got.Kind != localapi.CallerRefused || got.Reason == "" {
		t.Fatalf("caller = %+v, want a refusal with a reason", got)
	}
}

func TestAnotherUserIsClosedBeforeItIsRead(t *testing.T) {
	var served atomic.Int32
	path := serve(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		served.Add(1)
		writeJSON(w, localapi.Caller{})
	}), localsock.WithPeerFunc(func(*net.UnixConn) (localsock.Peer, error) {
		return localsock.Peer{PID: 1, UID: os.Getuid() + 1}, nil
	}))
	_, err := localapi.NewClient(path).Whoami(context.Background())
	if err == nil {
		t.Fatal("a connection of another user was answered")
	}
	if served.Load() != 0 {
		t.Fatal("the handler saw a request of another user")
	}
}

func TestUnreadableCredentialsAreRefused(t *testing.T) {
	path := serve(t, http.NotFoundHandler(), localsock.WithPeerFunc(func(*net.UnixConn) (localsock.Peer, error) {
		return localsock.Peer{}, errors.New("no credentials")
	}))
	if _, err := localapi.NewClient(path).Whoami(context.Background()); err == nil {
		t.Fatal("a connection with unreadable credentials was answered")
	}
}

func TestClientSaysWhenNothingListens(t *testing.T) {
	missing := filepath.Join(shortDir(t), localapi.SocketFile)
	_, err := localapi.NewClient(missing).Status(context.Background())
	if !errors.Is(err, localapi.ErrNotRunning) {
		t.Fatalf("a missing socket gave %v, want ErrNotRunning", err)
	}
}

func TestClientReadsTheErrorEnvelope(t *testing.T) {
	path := serve(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		protocol.WriteError(w, protocol.NewError(protocol.CodeForbidden, "no"))
	}))
	_, err := localapi.NewClient(path).Status(context.Background())
	if !protocol.IsCode(err, protocol.CodeForbidden) {
		t.Fatalf("got %v, want a forbidden refusal", err)
	}
}

func TestSystemProcsReadsThisProcess(t *testing.T) {
	info, err := localsock.SystemProcs().Read(os.Getpid())
	if err != nil {
		t.Fatal(err)
	}
	if info.PID != os.Getpid() || info.PPID != os.Getppid() {
		t.Fatalf("read %+v, want pid %d and parent %d", info, os.Getpid(), os.Getppid())
	}
	if sid, err := unix.Getsid(0); err != nil || info.SID != sid {
		t.Fatalf("read session %d, want %d (%v)", info.SID, sid, err)
	}
	started := time.UnixMilli(info.StartedAtMs)
	if started.After(time.Now()) || time.Since(started) > time.Hour {
		t.Fatalf("this process started at %v, which is not within the last hour", started)
	}
	if _, err := localsock.SystemProcs().Read(2147483000); !errors.Is(err, localsock.ErrNoProcess) {
		t.Fatalf("a missing process gave %v, want ErrNoProcess", err)
	}
}
