// Package checkout is what atcd does at a repository's checkout path (data-model.md, "Checkout paths";
// worker-protocol.md, "Heartbeat" and "On-demand relay WebSocket"): it says whether the path holds the repository,
// and clones the repository into a missing path. Git runs with no shell, with GIT_TERMINAL_PROMPT=0, in the
// environment the caller gives, so it uses the machine's own configuration, credential helper and SSH agent. No
// remote URL leaves this package: a check answers a state, and a clone's message has any user and password of a
// URL removed.
package checkout

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/bkuberek/codeatc/internal/protocol"
)

// Limits of Git's commands.
const (
	// CheckLimit bounds each Git command of a check.
	CheckLimit = 10 * time.Second
	// CloneLimit bounds a clone.
	CloneLimit = 10 * time.Minute
)

// Git is how a check or a clone runs Git: its path and its environment, to which GIT_TERMINAL_PROMPT=0 is added.
type Git struct {
	Path string // "" looks git up on PATH
	Env  []string
}

func (g Git) command(ctx context.Context, args ...string) (*exec.Cmd, error) {
	path := g.Path
	if path == "" {
		var err error
		if path, err = exec.LookPath("git"); err != nil {
			return nil, errors.New("git is not installed")
		}
	}
	cmd := exec.CommandContext(ctx, path, args...)
	cmd.Env = append(append([]string(nil), g.Env...), "GIT_TERMINAL_PROMPT=0")
	cmd.WaitDelay = 2 * time.Second
	return cmd, nil
}

// run runs a Git command with CheckLimit and returns its standard output. timedOut is true when it did not finish
// in time or could not start; err is the command's failure otherwise.
func (g Git) run(ctx context.Context, args ...string) (out string, timedOut bool, err error) {
	ctx, cancel := context.WithTimeout(ctx, CheckLimit)
	defer cancel()
	cmd, err := g.command(ctx, args...)
	if err != nil {
		return "", true, err
	}
	var stdout bytes.Buffer
	cmd.Stdout = &stdout
	err = cmd.Run()
	if ctx.Err() != nil {
		return "", true, ctx.Err()
	}
	var exit *exec.ExitError
	if err != nil && !errors.As(err, &exit) {
		return "", true, err
	}
	return stdout.String(), false, err
}

// Check says what is at path for the repository whose URL is repoURL: missing (nothing, or an empty directory),
// not_repository (a file, or a directory that is not the top of a Git work tree), different_remote (no remote of
// the work tree names the repository), ready, or unknown (Git could not run or did not answer in time).
func Check(ctx context.Context, git Git, repoURL, path string) string {
	info, err := os.Stat(path)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return protocol.CheckoutMissing
	case err != nil:
		return protocol.CheckoutUnknown
	case !info.IsDir():
		return protocol.CheckoutNotRepository
	}
	empty, err := emptyDir(path)
	if err != nil {
		return protocol.CheckoutUnknown
	}
	if empty {
		return protocol.CheckoutMissing
	}
	top, timedOut, err := git.run(ctx, "-C", path, "rev-parse", "--show-toplevel")
	switch {
	case timedOut:
		return protocol.CheckoutUnknown
	case err != nil || !samePath(strings.TrimSpace(top), path):
		return protocol.CheckoutNotRepository
	}
	remotes, timedOut, err := git.run(ctx, "-C", path, "config", "--get-regexp", `^remote\..*\.url$`)
	switch {
	case timedOut:
		return protocol.CheckoutUnknown
	case err != nil: // exit 1: no remote at all
		return protocol.CheckoutDifferentRemote
	}
	want := protocol.RepositoryPath(repoURL)
	for _, line := range strings.Split(remotes, "\n") {
		_, url, ok := strings.Cut(strings.TrimSpace(line), " ")
		if ok && want != "" && protocol.RepositoryPath(url) == want {
			return protocol.CheckoutReady
		}
	}
	return protocol.CheckoutDifferentRemote
}

// samePath says whether two paths name one directory, through links.
func samePath(a, b string) bool {
	if a == "" {
		return false
	}
	ra, errA := filepath.EvalSymlinks(a)
	rb, errB := filepath.EvalSymlinks(b)
	if errA != nil || errB != nil {
		return filepath.Clean(a) == filepath.Clean(b)
	}
	return ra == rb
}

// EmptyDir says whether the directory holds nothing: a clone can go there.
func EmptyDir(path string) (bool, error) { return emptyDir(path) }

// emptyDir says whether the directory holds nothing.
func emptyDir(path string) (bool, error) {
	f, err := os.Open(path)
	if err != nil {
		return false, err
	}
	defer func() { _ = f.Close() }()
	_, err = f.Readdirnames(1)
	if errors.Is(err, io.EOF) {
		return true, nil
	}
	return false, err
}

// Refusal is a clone that did not start: its reason (protocol.CloneReason*) and what to tell the owner.
type Refusal struct {
	Reason  string
	Message string
}

func (r *Refusal) Error() string { return r.Reason + ": " + r.Message }

// Failure is a clone that ran and did not clone: git_failed or timed_out, with Git's last error line.
type Failure struct {
	Reason  string
	Message string
}

func (f *Failure) Error() string { return f.Reason + ": " + f.Message }

// Progress receives Git's progress: its current step and how far it is, 0 to 100.
type Progress func(phase string, percent int)

// progressLine is one of Git's progress lines: "Receiving objects:  45% (450/1000)", with "remote: " before the
// steps the server runs.
var progressLine = regexp.MustCompile(`^(?:remote: )?([A-Za-z][A-Za-z ]{0,62}):\s+(\d{1,3})%`)

// Clone clones repoURL into path, which must not exist or be an empty directory, within CloneLimit. It refuses
// (*Refusal) a URL with credentials, a path that holds something, and a path another clone of this process is
// writing; it fails (*Failure) when Git does. After a failure, or when ctx ends first, it removes what it left: the
// path when it did not exist before, or its contents when it was an empty directory.
func Clone(ctx context.Context, git Git, repoURL, path string, progress Progress) error {
	if protocol.URLHasCredentials(repoURL) {
		return &Refusal{protocol.CloneReasonCredentialsInURL,
			"the repository URL carries a user or password; use an SSH URL or the machine's Git credential helper"}
	}
	if !filepath.IsAbs(path) {
		return &Refusal{protocol.CloneReasonNotRegistered, fmt.Sprintf("%s is not an absolute path", path)}
	}
	unlock, ok := TryLock(path)
	if !ok {
		return &Refusal{protocol.CloneReasonBusy, fmt.Sprintf("another clone is writing %s", path)}
	}
	defer unlock()
	existed := false
	switch info, err := os.Stat(path); {
	case errors.Is(err, fs.ErrNotExist):
	case err != nil:
		return &Refusal{protocol.CloneReasonExists, fmt.Sprintf("%s cannot be read: %v", path, err)}
	case !info.IsDir():
		return &Refusal{protocol.CloneReasonExists, fmt.Sprintf("%s is a file", path)}
	default:
		empty, err := emptyDir(path)
		if err != nil || !empty {
			return &Refusal{protocol.CloneReasonExists, fmt.Sprintf("%s is not empty: only a missing path or an empty directory is cloned into", path)}
		}
		existed = true
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return &Failure{protocol.CloneReasonGitFailed, fmt.Sprintf("the parent of %s cannot be made: %v", path, err)}
	}
	err := runClone(ctx, git, repoURL, path, progress)
	if err != nil {
		cleanUp(path, existed)
	}
	return err
}

func runClone(ctx context.Context, git Git, repoURL, path string, progress Progress) error {
	ctx, cancel := context.WithTimeout(ctx, CloneLimit)
	defer cancel()
	cmd, err := git.command(ctx, "clone", "--progress", "--", repoURL, path)
	if err != nil {
		return &Failure{protocol.CloneReasonGitFailed, err.Error()}
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		return &Failure{protocol.CloneReasonGitFailed, err.Error()}
	}
	if err := cmd.Start(); err != nil {
		return &Failure{protocol.CloneReasonGitFailed, err.Error()}
	}
	last := readProgress(stderr, progress)
	err = cmd.Wait()
	switch {
	case err == nil:
		return nil
	case errors.Is(ctx.Err(), context.DeadlineExceeded):
		return &Failure{protocol.CloneReasonTimedOut, fmt.Sprintf("git clone did not finish within %s", CloneLimit)}
	case ctx.Err() != nil:
		return &Failure{protocol.CloneReasonRelayLost, "the clone was stopped"}
	}
	if last == "" {
		last = err.Error()
	}
	return &Failure{protocol.CloneReasonGitFailed, Message(last)}
}

// readProgress reads Git's standard error to its end: each progress line goes to progress, and it returns the last
// other line, which says why a failed clone failed.
func readProgress(r io.Reader, progress Progress) string {
	scanner := bufio.NewScanner(r)
	scanner.Buffer(make([]byte, 4096), 64*1024)
	scanner.Split(splitLines)
	last := ""
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		if m := progressLine.FindStringSubmatch(line); m != nil {
			if pct, err := strconv.Atoi(m[2]); err == nil && pct <= 100 && progress != nil {
				progress(strings.TrimSpace(m[1]), pct)
			}
			continue
		}
		last = line
	}
	return last
}

// splitLines splits on \n and on the \r that Git's progress rewrites its line with.
func splitLines(data []byte, atEOF bool) (int, []byte, error) {
	if i := bytes.IndexAny(data, "\r\n"); i >= 0 {
		return i + 1, data[:i], nil
	}
	if atEOF && len(data) > 0 {
		return len(data), data, nil
	}
	return 0, nil, nil
}

// cleanUp removes what a failed clone left at path: the path itself when it did not exist before, or its contents
// when it was an empty directory.
func cleanUp(path string, existed bool) {
	if !existed {
		_ = os.RemoveAll(path)
		return
	}
	entries, err := os.ReadDir(path)
	if err != nil {
		return
	}
	for _, e := range entries {
		_ = os.RemoveAll(filepath.Join(path, e.Name()))
	}
}

// Message is a line of Git's output fit to leave the machine: any user and password of a URL removed, at most
// protocol.MaxCloneMessageRunes characters.
func Message(line string) string {
	line = Scrub(strings.TrimSpace(line))
	if utf8.RuneCountInString(line) <= protocol.MaxCloneMessageRunes {
		return line
	}
	runes := []rune(line)
	return string(runes[:protocol.MaxCloneMessageRunes-1]) + "…"
}

// Scrub removes the user and password of every URL in text: https://user:secret@host/x becomes https://host/x.
func Scrub(text string) string {
	var out strings.Builder
	for len(text) > 0 {
		at := strings.Index(text, "://")
		if at < 0 {
			out.WriteString(text)
			break
		}
		out.WriteString(text[:at+3])
		text = text[at+3:]
		end := strings.IndexAny(text, " \t\r\n/'\"")
		if end < 0 {
			end = len(text)
		}
		host := text[:end]
		if i := strings.LastIndex(host, "@"); i >= 0 {
			host = host[i+1:]
		}
		out.WriteString(host)
		text = text[end:]
	}
	if !utf8.ValidString(out.String()) {
		return strings.ToValidUTF8(out.String(), "?")
	}
	return out.String()
}

// The paths a clone of this process is writing, from Clone here or a launch.
var locks = struct {
	mu   sync.Mutex
	held map[string]chan struct{}
}{held: map[string]chan struct{}{}}

func lockKey(path string) string { return filepath.Clean(path) }

// TryLock takes the path for a clone, and false when another clone of this process holds it.
func TryLock(path string) (unlock func(), ok bool) {
	key := lockKey(path)
	locks.mu.Lock()
	defer locks.mu.Unlock()
	if _, held := locks.held[key]; held {
		return nil, false
	}
	done := make(chan struct{})
	locks.held[key] = done
	return release(key, done), true
}

// Lock takes the path for a clone, and waits while another clone of this process holds it.
func Lock(ctx context.Context, path string) (unlock func(), err error) {
	key := lockKey(path)
	for {
		locks.mu.Lock()
		wait, held := locks.held[key]
		if !held {
			done := make(chan struct{})
			locks.held[key] = done
			locks.mu.Unlock()
			return release(key, done), nil
		}
		locks.mu.Unlock()
		select {
		case <-wait:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
}

func release(key string, done chan struct{}) func() {
	var once sync.Once
	return func() {
		once.Do(func() {
			locks.mu.Lock()
			delete(locks.held, key)
			locks.mu.Unlock()
			close(done)
		})
	}
}
