// Package tmux finds the tmux servers of the owner and lists their panes for session discovery
// (session-discovery.md, "tmux sockets"). Reads go through the restricted tmux.Observer of internal/tmux,
// so discovery lists panes and reads their visible screens on any server, including the console's own.
package tmux

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	labtmux "github.com/bkuberek/codeatc/internal/tmux"
	"github.com/bkuberek/codeatc/internal/toolpath"
)

// Pane is one tmux pane, joined to the socket it was listed on.
type Pane struct {
	// SocketPath is the full path of the socket of the server that holds the pane.
	SocketPath string
	// PID is the pane's process, the shell or command tmux started.
	PID int
	// Session is the session's name, WindowID is `@<n>` and PaneID is `%<n>`.
	Session  string
	WindowID string
	PaneID   string
	// TTY is the pane's terminal device, such as /dev/ttys018 or /dev/pts/0.
	TTY string
	// Lane, Launch and Generation are the session's @lab_lane, @lab_launch and @lab_generation options.
	Lane       string
	Launch     string
	Generation string
	// Dead says the pane's process ended and tmux kept the pane.
	Dead bool
}

// Target is the `<session>:<window_id>.<pane_id>` form that session rows carry (`tmux_target`).
func (p Pane) Target() string { return p.Session + ":" + p.WindowID + "." + p.PaneID }

// Console says whether the pane is on one of the console's own servers: the socket file `codeatc`, or until v1.0.0
// `lab-console`, which holds the sessions a labd launched before the rename (deployment.md, "Old tmux socket").
func (p Pane) Console() bool {
	return slices.Contains(labtmux.ConsoleSockets, filepath.Base(p.SocketPath))
}

// Managed says whether the console launched the session: its pane is on the console's socket and its tmux
// session has @lab_lane set.
func (p Pane) Managed() bool { return p.Console() && p.Lane != "" }

// ErrNoServer means no tmux server answers on a socket. Discovery skips such a socket and never deletes it.
var ErrNoServer = errors.New("no tmux server on the socket")

// Source finds the tmux servers and lists their panes. Discovery reads tmux only through it.
type Source interface {
	// Sockets returns the full path of every socket file of the user's socket directory.
	Sockets(ctx context.Context) ([]string, error)
	// ListPanes lists the panes of the server on a socket, or returns ErrNoServer when none answers.
	ListPanes(ctx context.Context, socketPath string) ([]Pane, error)
}

// ScreenSource optionally supplies styled visible screens of verified session panes.
// Sources without screens retain provider-only state derivation.
type ScreenSource interface {
	Screen(ctx context.Context, socketPath, target string) (string, error)
}

// observerSource reads the socket directory and lists panes through a restricted tmux.Observer.
type observerSource struct {
	dir     string
	options labtmux.Options
	// found remembers where tmux was found, so that a cycle looks it up with one stat.
	found toolpath.Cache
	dial  func(context.Context, string, string) (net.Conn, error)
}

// NewSource returns the Source for the socket directory dir, running tmux with the given options. Every
// ListPanes call builds an Observer for the socket it is asked about, so one Source serves every socket.
func NewSource(dir string, options labtmux.Options) Source {
	return &observerSource{dir: dir, options: options}
}

func (s *observerSource) Sockets(context.Context) ([]string, error) { return Sockets(s.dir) }

// binary returns the options with tmux's path filled in: the one the options name, or the first tmux on the
// PATH or in the usual tool directories, which a service manager's bare PATH leaves out. It is
// labtmux.ErrNoTmux when there is none.
func (s *observerSource) binary() (labtmux.Options, error) {
	options := s.options
	if options.Binary != "" {
		return options, nil
	}
	dirs := options.SearchDirs
	if dirs == nil {
		home, _ := os.UserHomeDir()
		dirs = toolpath.Dirs(os.Getenv("PATH"), home)
	}
	path, ok := s.found.Find(dirs, labtmux.Binary)
	if !ok {
		return options, labtmux.ErrNoTmux
	}
	options.Binary = path
	return options, nil
}

func (s *observerSource) ListPanes(ctx context.Context, socketPath string) ([]Pane, error) {
	dial := s.dial
	if dial == nil {
		dialer := &net.Dialer{Timeout: 100 * time.Millisecond}
		dial = dialer.DialContext
	}
	conn, err := dial(ctx, "unix", socketPath)
	if errors.Is(err, syscall.ECONNREFUSED) || errors.Is(err, syscall.ENOENT) {
		return nil, ErrNoServer
	}
	if err == nil {
		_ = conn.Close()
	}
	options, err := s.binary()
	if err != nil {
		return nil, err
	}
	observer, err := labtmux.NewObserver(socketPath, options)
	if err != nil {
		return nil, err
	}
	infos, err := observer.ListPanes(ctx)
	if errors.Is(err, labtmux.ErrNotFound) {
		return nil, ErrNoServer
	}
	if err != nil {
		return nil, err
	}
	panes := make([]Pane, len(infos))
	for i, info := range infos {
		panes[i] = Pane{
			SocketPath: socketPath, PID: info.PID, Session: info.Session, WindowID: info.WindowID, PaneID: info.PaneID,
			TTY: info.TTY, Lane: info.Lane, Launch: info.Launch, Generation: info.Generation, Dead: info.Dead,
		}
	}
	return panes, nil
}

// Screen reads only the visible pane, retaining styles that distinguish hints from drafts.
func (s *observerSource) Screen(ctx context.Context, socketPath, target string) (string, error) {
	options, err := s.binary()
	if err != nil {
		return "", err
	}
	observer, err := labtmux.NewObserver(socketPath, options)
	if err != nil {
		return "", err
	}
	return observer.Screen(ctx, target)
}

// SocketDir returns the directory that holds this user's tmux sockets: ${TMUX_TMPDIR:-/tmp}/tmux-<uid>.
func SocketDir(tmpdir string, uid int) string {
	if tmpdir == "" {
		tmpdir = "/tmp"
	}
	return filepath.Join(tmpdir, "tmux-"+strconv.Itoa(uid))
}

// Sockets returns the full path of every socket file in the directory, sorted. A directory that does not
// exist holds none.
func Sockets(dir string) ([]string, error) {
	entries, err := os.ReadDir(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read tmux socket directory: %w", err)
	}
	var sockets []string
	for _, e := range entries {
		if e.Type()&fs.ModeSocket != 0 {
			sockets = append(sockets, filepath.Join(dir, e.Name()))
		}
	}
	slices.Sort(sockets)
	return sockets, nil
}

// CapturedHeader is the first line of the pane listing of a fixture.
const CapturedHeader = "socket\tpane_pid\tsession_name\twindow_id\tpane_id\tpane_tty\t@lab_lane"

// ParseCaptured reads the pane listing of a fixture: a header, then one pane per line with the columns
// socket name, pane_pid, session_name, window_id, pane_id, pane_tty and @lab_lane, and optionally
// @lab_launch and @lab_generation. The socket name is joined to dir to make the socket path.
func ParseCaptured(text, dir string) ([]Pane, error) {
	var panes []Pane
	sc := bufio.NewScanner(strings.NewReader(text))
	first := true
	for sc.Scan() {
		line := sc.Text()
		if first {
			first = false
			if strings.HasPrefix(line, "socket\t") {
				continue
			}
		}
		if strings.TrimSpace(line) == "" {
			continue
		}
		cols := strings.Split(line, "\t")
		if len(cols) < 6 {
			return nil, fmt.Errorf("pane line %q has %d columns, want at least 6", line, len(cols))
		}
		pid, err := strconv.Atoi(cols[1])
		if err != nil {
			return nil, fmt.Errorf("pane line %q: pid: %w", line, err)
		}
		pane := Pane{SocketPath: filepath.Join(dir, cols[0]), PID: pid, Session: cols[2], WindowID: cols[3], PaneID: cols[4], TTY: cols[5]}
		if len(cols) > 6 {
			pane.Lane = cols[6]
		}
		if len(cols) > 7 {
			pane.Launch = cols[7]
		}
		if len(cols) > 8 {
			pane.Generation = cols[8]
		}
		panes = append(panes, pane)
	}
	return panes, sc.Err()
}

// StaticSource is a Source over fixed panes by socket path, for tests and fixtures.
type StaticSource map[string][]Pane

// Sockets returns the sockets of the map, sorted.
func (s StaticSource) Sockets(context.Context) ([]string, error) {
	sockets := make([]string, 0, len(s))
	for path := range s {
		sockets = append(sockets, path)
	}
	slices.Sort(sockets)
	return sockets, nil
}

// ListPanes returns the panes of a socket, or ErrNoServer for one the map does not hold.
func (s StaticSource) ListPanes(_ context.Context, socketPath string) ([]Pane, error) {
	panes, ok := s[socketPath]
	if !ok {
		return nil, ErrNoServer
	}
	return panes, nil
}
