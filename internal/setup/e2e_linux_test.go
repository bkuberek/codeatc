//go:build linux

package setup_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/bkuberek/codeatc/internal/fakeagent"
	"github.com/bkuberek/codeatc/internal/setup/setuptest"
)

// The end-to-end test of `atc-tower setup local` (deployment.md, "Setup and teardown", Tests): the real binaries,
// in a throwaway home, against the fake systemctl, which runs the units it is given. Setup reaches a console that
// answers and an atcd that reports; a second run writes nothing, restarts nothing and prints no token; teardown
// --purge leaves no file.
func TestSetupLocalRunsTheConsoleAndLabdAndTeardownLeavesNothing(t *testing.T) {
	if testing.Short() {
		t.Skip("builds the binaries and runs them")
	}
	if _, err := exec.LookPath("tmux"); err != nil {
		t.Skip("tmux is not installed: this test runs against the real tool")
	}
	box := setuptest.New(t)
	bin := filepath.Join(box.Dir, "bin")
	build(t, bin+"/atc-tower", "../../cmd/atc-tower")
	build(t, bin+"/atcd", "../../cmd/atcd")
	// The fake agent CLI runs under its own file name, so that no real atcd on the machine takes it for a session.
	fake := filepath.Join(box.Dir, "atc-fake-agent")
	build(t, fake, "../daemon/terminal/testdata/fakecli")
	for _, name := range []string{"claude", "codex"} {
		if _, err := fakeagent.Install(fake, box.Tools, name); err != nil {
			t.Fatal(err)
		}
	}

	port, otlp := freePorts(t)
	listen := "127.0.0.1:" + strconv.Itoa(port)
	host := "codeatc.localhost:" + strconv.Itoa(port)
	env := box.Environ("ATCD_OTLP_ADDR=127.0.0.1:" + strconv.Itoa(otlp))
	setupLocal := []string{"setup", "local", "--listen", listen, "--machine", "test-box"}

	status, stdout, stderr := runIn(t, env, bin+"/atc-tower", setupLocal...)
	if status != 0 {
		t.Fatalf("setup local exited %d\nstdout:\n%s\nstderr:\n%s\nconsole:\n%s\nlabd:\n%s", status, stdout, stderr,
			box.ServiceLog("atc-tower.service"), box.ServiceLog("atcd.service"))
	}
	tokens := ownerToken.FindAllStringSubmatch(stdout, -1)
	if len(tokens) != 1 {
		t.Fatalf("setup printed %d owner tokens:\n%s", len(tokens), stdout)
	}
	token := tokens[0][1]
	if strings.Contains(stderr, token) {
		t.Error("the owner token is on standard error")
	}
	if !strings.Contains(stdout, "Sign in at http://"+host) {
		t.Errorf("setup does not say where to sign in:\n%s", stdout)
	}
	files := []string{
		filepath.Join(box.Home, ".config", "atc-tower", "env"),
		filepath.Join(box.Home, ".config", "atcd", "service.env"),
		filepath.Join(box.Home, ".config", "systemd", "user", "atc-tower.service"),
		filepath.Join(box.Home, ".config", "systemd", "user", "atcd.service"),
	}
	envFile, err := os.ReadFile(files[0])
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(envFile), token) {
		t.Fatal("the env file holds the owner token")
	}

	cookie := signIn(t, port, host, token)
	machine := waitForReport(t, port, host, cookie, "test-box")
	if machine["status"] == nil {
		t.Errorf("the machine view: %v", machine)
	}

	// A second run on a working install writes nothing, restarts nothing and prints no token.
	stamps := modTimes(t, files)
	consolePID, _ := box.PID("atc-tower.service")
	labdPID, _ := box.PID("atcd.service")
	n := len(box.SystemdCalls(t))
	status, stdout, stderr = runIn(t, env, bin+"/atc-tower", setupLocal...)
	if status != 0 {
		t.Fatalf("a second setup exited %d\n%s\n%s", status, stdout, stderr)
	}
	if hex64.MatchString(stdout + stderr) {
		t.Errorf("a second setup printed a token:\n%s", stdout)
	}
	if !strings.Contains(stdout, "the console runs") || !strings.Contains(stdout, "atcd runs") {
		t.Errorf("a second setup does not say that both run:\n%s", stdout)
	}
	for _, call := range box.SystemdCalls(t)[n:] {
		if !strings.HasPrefix(call, "is-enabled ") && !strings.HasPrefix(call, "is-active ") {
			t.Errorf("a second setup called systemctl %s", call)
		}
	}
	if got := modTimes(t, files); !slices.Equal(got, stamps) {
		t.Error("a second setup wrote a file")
	}
	if pid, _ := box.PID("atc-tower.service"); pid != consolePID {
		t.Error("a second setup restarted the console")
	}
	if pid, _ := box.PID("atcd.service"); pid != labdPID {
		t.Error("a second setup restarted atcd")
	}

	// A run after atcd lost its state joins it again under the same name: once the console has marked the earlier
	// machine unreachable, setup revokes it as the owner would, stops the console, which holds the SQLite file's
	// lock, makes a join token, and starts the console again.
	earlier, _ := machine["id"].(string)
	status, stdout, stderr = runIn(t, env, bin+"/atcd", "teardown", "--purge")
	if status != 0 {
		t.Fatalf("atcd teardown exited %d\n%s\n%s", status, stdout, stderr)
	}
	status, stdout, stderr = runIn(t, env, bin+"/atc-tower", setupLocal...)
	if status != 0 {
		t.Fatalf("setup after atcd's teardown exited %d\n%s\n%s", status, stdout, stderr)
	}
	revoked := "revoked the earlier machine test-box (" + earlier + "): no atcd runs for it\n"
	if strings.Count(stdout, "revoked the earlier machine") != 1 || !strings.Contains(stdout, revoked) {
		t.Errorf("setup does not say once that it revoked %s:\n%s", earlier, stdout)
	}
	if !strings.Contains(stdout, "stopping the console to prepare its database") || !strings.Contains(stdout, "the console was started") {
		t.Errorf("setup did not stop and start the console:\n%s", stdout)
	}
	if hex64.MatchString(stdout) {
		t.Error("setup made a new owner token")
	}
	if pid, _ := box.PID("atc-tower.service"); pid == consolePID {
		t.Error("the console kept running while setup prepared its database")
	}
	cookie = signIn(t, port, host, token)
	if rejoined := waitForReport(t, port, host, cookie, "test-box"); rejoined["id"] == earlier {
		t.Error("atcd did not join as a new machine")
	}
	resp := request(t, port, host, http.MethodGet, "/v1/machines/"+earlier, cookie, nil)
	var old map[string]any
	if err := json.Unmarshal(resp.body, &old); err != nil || old["status"] != "revoked" || old["revoked_at"] == nil {
		t.Errorf("the earlier machine: %d %s", resp.status, resp.body)
	}

	status, stdout, stderr = runIn(t, env, bin+"/atc-tower", "teardown", "--purge")
	if status != 0 {
		t.Fatalf("teardown exited %d\n%s\n%s", status, stdout, stderr)
	}
	for _, unit := range []string{"atc-tower.service", "atcd.service"} {
		if _, running := box.PID(unit); running {
			t.Errorf("%s still runs", unit)
		}
	}
	var left []string
	_ = filepath.WalkDir(box.Home, func(path string, d os.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			left = append(left, path)
		}
		return nil
	})
	if len(left) > 0 {
		t.Errorf("teardown --purge left %q\n%s", left, stdout)
	}
	for _, dir := range []string{".config/atc-tower", ".config/atcd", ".local/share/atc-tower", ".local/state/atcd"} {
		if _, err := os.Stat(filepath.Join(box.Home, dir)); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("~/%s is still there", dir)
		}
	}
}

var (
	ownerToken = regexp.MustCompile(`(?m)^\s+([0-9a-f]{64})\s*$`)
	hex64      = regexp.MustCompile(`[0-9a-f]{64}`)
)

func goTool() string {
	if path, err := exec.LookPath("go"); err == nil {
		return path
	}
	return filepath.Join(os.Getenv("GOROOT"), "bin", "go")
}

func build(t *testing.T, out, pkg string) {
	t.Helper()
	cmd := exec.Command(goTool(), "build", "-o", out, pkg)
	cmd.Env = append(os.Environ(), "CGO_ENABLED=0")
	if raw, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("build %s: %v\n%s", pkg, err, raw)
	}
}

// freePorts asks the OS for two distinct ports while holding both listeners.
func freePorts(t *testing.T) (int, int) {
	t.Helper()
	ports := make([]int, 0, 2)
	for range 2 {
		listener, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		defer listener.Close()
		ports = append(ports, listener.Addr().(*net.TCPAddr).Port)
	}
	return ports[0], ports[1]
}

// runIn runs a binary in an environment of its own, and returns its exit status and output.
func runIn(t *testing.T, env []string, binary string, args ...string) (int, string, string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, binary, args...)
	cmd.Env = env
	cmd.Dir = filepath.Dir(binary)
	var out, errOut bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errOut
	err := cmd.Run()
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		return exit.ExitCode(), out.String(), errOut.String()
	}
	if err != nil {
		t.Fatal(err)
	}
	return 0, out.String(), errOut.String()
}

// answer is what the console answered.
type answer struct {
	status  int
	cookies []*http.Cookie
	body    []byte
}

// request asks the console at its loopback port with the console's own name in Host, as a browser on the machine
// does.
func request(t *testing.T, port int, host, method, path, cookie string, body any) answer {
	t.Helper()
	var reader io.Reader
	if body != nil {
		raw, _ := json.Marshal(body)
		reader = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(t.Context(), method, fmt.Sprintf("http://127.0.0.1:%d%s", port, path), reader)
	if err != nil {
		t.Fatal(err)
	}
	req.Host = host
	if method != http.MethodGet {
		req.Header.Set("Origin", "http://"+host)
		req.Header.Set("Content-Type", "application/json")
	}
	if cookie != "" {
		req.Header.Set("Cookie", cookie)
	}
	client := &http.Client{Timeout: 10 * time.Second, Transport: &http.Transport{Proxy: nil}}
	resp, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	return answer{status: resp.StatusCode, cookies: resp.Cookies(), body: raw}
}

func signIn(t *testing.T, port int, host, token string) string {
	t.Helper()
	resp := request(t, port, host, http.MethodPost, "/v1/session", "", map[string]string{"token": token})
	if resp.status/100 != 2 {
		t.Fatalf("sign-in: %d %s", resp.status, resp.body)
	}
	for _, c := range resp.cookies {
		if c.Name == "lab_session" {
			return c.Name + "=" + c.Value
		}
	}
	t.Fatal("sign-in set no session cookie")
	return ""
}

// waitForReport waits until the machine is enrolled and has reported, and returns its view.
func waitForReport(t *testing.T, port int, host, cookie, name string) map[string]any {
	t.Helper()
	var last []byte
	for deadline := time.Now().Add(60 * time.Second); time.Now().Before(deadline); time.Sleep(250 * time.Millisecond) {
		resp := request(t, port, host, http.MethodGet, "/v1/machines", cookie, nil)
		raw := resp.body
		last = raw
		if resp.status != http.StatusOK {
			continue
		}
		var body struct {
			Machines []map[string]any `json:"machines"`
		}
		if err := json.Unmarshal(raw, &body); err != nil {
			t.Fatal(err)
		}
		for _, m := range body.Machines {
			if m["name"] == name && m["reported_at"] != nil {
				return m
			}
		}
	}
	t.Fatalf("the machine %s did not report: %s", name, last)
	return nil
}

func modTimes(t *testing.T, files []string) []time.Time {
	t.Helper()
	var out []time.Time
	for _, file := range files {
		info, err := os.Stat(file)
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, info.ModTime())
	}
	return out
}
