// Package checkout is what atcd does at a repository's checkout path (data-model.md, "Checkout paths";
// worker-protocol.md, "Heartbeat" and "On-demand relay WebSocket"): it says whether the path holds the repository,
// and clones the repository into a missing path. Git runs with no shell, with GIT_TERMINAL_PROMPT=0 and LC_ALL=C,
// in the environment the caller gives, so it uses the machine's own configuration, credential helper and SSH agent. No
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
	"runtime"
	"slices"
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

// GitEnv is the environment atcd runs a Git command with: env without LANGUAGE, with LC_ALL=C so that Git's messages
// are English whatever language the owner's machine uses (atcd compares the lock reason of a worktree, reads the
// progress of a clone and quotes errors), and with GIT_TERMINAL_PROMPT=0, so a credential prompt fails instead of
// waiting for a keyboard nobody holds.
func GitEnv(env []string) []string {
	out := make([]string, 0, len(env)+2)
	for _, kv := range env {
		if !strings.HasPrefix(kv, "LANGUAGE=") {
			out = append(out, kv)
		}
	}
	return append(out, "LC_ALL=C", "GIT_TERMINAL_PROMPT=0")
}

// Git is how a check or a clone runs Git: its path and its environment, as GitEnv makes it.
type Git struct {
	Path string // "" looks git up on PATH
	Env  []string
	// Limit bounds a clone; zero is CloneLimit.
	Limit time.Duration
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
	cmd.Env = GitEnv(g.Env)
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

// Check says what is at path for the repository whose URL is repoURL: missing (nothing, an empty directory, or a
// directory that holds only other checkouts of the registry, nested, whose paths are below it: a clone goes there),
// not_repository (a file, or a directory that is not the top of a Git work tree), different_remote (no remote of
// the work tree names the repository), ready, or unknown (Git could not run or did not answer in time). nested is
// every checkout path of the registry on this machine; Check uses those below path.
func Check(ctx context.Context, git Git, repoURL, path string, nested []string) string {
	info, err := os.Stat(path)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return protocol.CheckoutMissing
	case err != nil:
		return protocol.CheckoutUnknown
	case !info.IsDir():
		return protocol.CheckoutNotRepository
	}
	top, timedOut, err := git.run(ctx, "-C", path, "rev-parse", "--show-toplevel")
	if timedOut {
		return protocol.CheckoutUnknown
	}
	if err == nil && SameDirectory(strings.TrimSpace(top), path) {
		return checkRemote(ctx, git, repoURL, path)
	}
	room, err := Placeholder(path, nested)
	switch {
	case err != nil:
		return protocol.CheckoutUnknown
	case room:
		return protocol.CheckoutMissing
	}
	return protocol.CheckoutNotRepository
}

// IsTopLevel says whether path is the top of a Git work tree. A Git that does not answer says no.
func IsTopLevel(ctx context.Context, git Git, path string) bool {
	top, _, err := git.run(ctx, "-C", path, "rev-parse", "--show-toplevel")
	return err == nil && SameDirectory(strings.TrimSpace(top), path)
}

// checkRemote is the state of the work tree at path: ready when one of its remotes names the repository.
func checkRemote(ctx context.Context, git Git, repoURL, path string) string {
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

// SameDirectory says whether two existing paths name the same directory, through links and case aliases.
func SameDirectory(a, b string) bool {
	infoA, errA := os.Stat(a)
	infoB, errB := os.Stat(b)
	return errA == nil && errB == nil && infoA.IsDir() && infoB.IsDir() && os.SameFile(infoA, infoB)
}

// Placeholder says whether the directory at path holds nothing but other checkouts of the registry nested below it,
// and the directories that lead to them: a clone can go there, around them. An empty directory is one. nested is
// every checkout path of the registry on this machine. A directory on the way to a nested checkout holds nothing
// else either, at any depth: a file beside the way would end up inside the new work tree.
func Placeholder(path string, nested []string) (bool, error) {
	return holdsOnlyWays(filepath.Clean(path), nestedBelow(path, nested))
}

// holdsOnlyWays says whether dir holds nothing but the checkouts of below and the directories that lead to them,
// whose own contents it checks the same way. A nested checkout's contents are its own.
func holdsOnlyWays(dir string, below []string) (bool, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return false, err
	}
	for _, e := range entries {
		sub := filepath.Join(dir, e.Name())
		if !e.IsDir() || !leadsTo(sub, below) {
			return false, nil
		}
		if slices.Contains(below, sub) {
			continue
		}
		if ok, err := holdsOnlyWays(sub, below); err != nil || !ok {
			return false, err
		}
	}
	return true, nil
}

// nestedBelow is the paths of nested that lie strictly below path.
func nestedBelow(path string, nested []string) []string {
	path = filepath.Clean(path)
	var out []string
	for _, n := range nested {
		n = filepath.Clean(n)
		if strings.HasPrefix(n, path+string(filepath.Separator)) {
			out = append(out, n)
		}
	}
	return out
}

// leadsTo says whether dir is one of the paths or an ancestor of one.
func leadsTo(dir string, paths []string) bool {
	for _, p := range paths {
		if p == dir || strings.HasPrefix(p, dir+string(filepath.Separator)) {
			return true
		}
	}
	return false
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

// Clone clones repoURL into path within the Git's limit (CloneLimit by default). path must not exist, or be a
// directory that holds nothing but other checkouts of the registry nested below it (Placeholder; an empty directory
// is one), or a link to such a directory. Git clones into a new directory beside path, and only a clone that worked
// moves into place: renamed to path when it did not exist, or entry by entry into the directory, never over an entry
// it holds. So a failure, or ctx ending first, removes nothing but that new directory. Clone refuses (*Refusal) a URL
// with credentials, a path that holds anything else or is a link to nothing, and a path another clone of this
// process is writing, or one above or below it; it fails (*Failure) when Git does.
func Clone(ctx context.Context, git Git, repoURL, path string, nested []string, progress Progress) error {
	if protocol.URLHasCredentials(repoURL) {
		return &Refusal{protocol.CloneReasonCredentialsInURL,
			"the repository URL carries a user, a password or a query; use an SSH URL or the machine's Git credential helper"}
	}
	if !filepath.IsAbs(path) {
		return &Refusal{protocol.CloneReasonNotRegistered, fmt.Sprintf("%s is not an absolute path", path)}
	}
	unlock, ok := TryLock(path)
	if !ok {
		return &Refusal{protocol.CloneReasonBusy, fmt.Sprintf("another clone is writing %s, or a path above or below it", path)}
	}
	defer unlock()
	return CloneLocked(ctx, git, repoURL, path, nested, progress)
}

// CloneLocked is Clone for a caller that holds the path's lock (Lock), as a launch does while it looks at its
// checkout.
func CloneLocked(ctx context.Context, git Git, repoURL, path string, nested []string, progress Progress) error {
	if protocol.URLHasCredentials(repoURL) {
		return &Refusal{protocol.CloneReasonCredentialsInURL,
			"the repository URL carries a user, a password or a query; use an SSH URL or the machine's Git credential helper"}
	}
	if !filepath.IsAbs(path) {
		return &Refusal{protocol.CloneReasonNotRegistered, fmt.Sprintf("%s is not an absolute path", path)}
	}
	path = filepath.Clean(path)
	fill, refusal := target(path, nested)
	if refusal != nil {
		return refusal
	}
	parent := filepath.Dir(path)
	if err := os.MkdirAll(parent, 0o755); err != nil {
		return &Failure{protocol.CloneReasonGitFailed, fmt.Sprintf("the parent of %s cannot be made: %v", path, err)}
	}
	tmp, err := os.MkdirTemp(parent, "."+filepath.Base(path)+".clone-")
	if err != nil {
		return &Failure{protocol.CloneReasonGitFailed, fmt.Sprintf("a directory beside %s cannot be made: %v", path, err)}
	}
	defer func() { _ = os.RemoveAll(tmp) }() // only the new directory: what moved into place is no longer in it
	if err := runClone(ctx, git, repoURL, tmp, progress); err != nil {
		return err
	}
	if !fill {
		if err := os.Rename(tmp, path); err != nil {
			return &Refusal{protocol.CloneReasonExists, fmt.Sprintf("%s appeared while the clone ran: %v", path, err)}
		}
		return nil
	}
	return moveInto(tmp, path)
}

// target says how a clone reaches path: false when path does not exist (the clone is renamed to it), true when it is
// a directory to move the clone into, and the refusal when it holds anything else.
func target(path string, nested []string) (bool, *Refusal) {
	link, err := os.Lstat(path)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return false, nil
	case err != nil:
		return false, &Refusal{protocol.CloneReasonExists, fmt.Sprintf("%s cannot be read: %v", path, err)}
	}
	info, err := os.Stat(path)
	switch {
	case errors.Is(err, fs.ErrNotExist) && link.Mode()&fs.ModeSymlink != 0:
		return false, &Refusal{protocol.CloneReasonExists, fmt.Sprintf("%s is a link to nothing: remove it or point it at a directory", path)}
	case err != nil:
		return false, &Refusal{protocol.CloneReasonExists, fmt.Sprintf("%s cannot be read: %v", path, err)}
	case !info.IsDir():
		return false, &Refusal{protocol.CloneReasonExists, fmt.Sprintf("%s is a file", path)}
	}
	room, err := Placeholder(path, nested)
	if err != nil || !room {
		return false, &Refusal{protocol.CloneReasonExists,
			fmt.Sprintf("%s is not empty: a clone goes only where nothing is, or around other checkouts of the project registry", path)}
	}
	return true, nil
}

// moveInto moves every entry of the finished clone at tmp into the directory dir, refusing before it moves anything
// when an entry of the clone is already there. When a move fails, the entries moved so far go back.
func moveInto(tmp, dir string) error {
	entries, err := os.ReadDir(tmp)
	if err != nil {
		return &Failure{protocol.CloneReasonGitFailed, err.Error()}
	}
	for _, e := range entries {
		if _, err := os.Lstat(filepath.Join(dir, e.Name())); !errors.Is(err, fs.ErrNotExist) {
			return &Refusal{protocol.CloneReasonExists,
				fmt.Sprintf("the repository holds %s, which is already at %s", e.Name(), filepath.Join(dir, e.Name()))}
		}
	}
	var moved []string
	for _, e := range entries {
		if err := os.Rename(filepath.Join(tmp, e.Name()), filepath.Join(dir, e.Name())); err != nil {
			for _, name := range moved {
				_ = os.Rename(filepath.Join(dir, name), filepath.Join(tmp, name))
			}
			return &Failure{protocol.CloneReasonGitFailed, fmt.Sprintf("the clone cannot be moved into %s: %v", dir, err)}
		}
		moved = append(moved, e.Name())
	}
	return nil
}

func runClone(ctx context.Context, git Git, repoURL, path string, progress Progress) error {
	limit := git.Limit
	if limit <= 0 {
		limit = CloneLimit
	}
	ctx, cancel := context.WithTimeout(ctx, limit)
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
		return &Failure{protocol.CloneReasonTimedOut, fmt.Sprintf("git clone did not finish within %s", limit)}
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

// The paths a clone of this process is writing, from Clone here or a launch. A clone holds its path and so every
// path above and below it: two clones of nested checkouts never run at once.
var locks = struct {
	mu   sync.Mutex
	held map[string]chan struct{}
}{held: map[string]chan struct{}{}}

// lockKey is the path a lock holds: through the links of its nearest existing ancestor, and in lowercase on macOS,
// whose file system ignores case, so two spellings of one place are one key.
func lockKey(path string) string {
	path = filepath.Clean(path)
	rest := ""
	for dir := path; ; dir = filepath.Dir(dir) {
		if resolved, err := filepath.EvalSymlinks(dir); err == nil {
			path = filepath.Join(resolved, rest)
			break
		}
		if dir == filepath.Dir(dir) {
			break
		}
		rest = filepath.Join(filepath.Base(dir), rest)
	}
	if runtime.GOOS == "darwin" {
		path = strings.ToLower(path)
	}
	return path
}

// overlapping is a held key at, above or below key. The caller holds locks.mu.
func overlapping(key string) (chan struct{}, bool) {
	sep := string(filepath.Separator)
	for held, done := range locks.held {
		if held == key || strings.HasPrefix(key, held+sep) || strings.HasPrefix(held, key+sep) || held == sep || key == sep {
			return done, true
		}
	}
	return nil, false
}

// TryLock takes the path for a clone, and false when another clone of this process holds it, or a path above or below
// it.
func TryLock(path string) (unlock func(), ok bool) {
	key := lockKey(path)
	locks.mu.Lock()
	defer locks.mu.Unlock()
	if _, held := overlapping(key); held {
		return nil, false
	}
	done := make(chan struct{})
	locks.held[key] = done
	return release(key, done), true
}

// Lock takes the path for a clone, and waits while another clone of this process holds it, or a path above or below
// it.
func Lock(ctx context.Context, path string) (unlock func(), err error) {
	key := lockKey(path)
	for {
		locks.mu.Lock()
		wait, held := overlapping(key)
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
