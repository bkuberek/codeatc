// Copied from RopeShift internal/adapters/tmux/tmux.go at a830cb4 (Capture, Screen, History, Keys, Type, Clients).

package tmux

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"unicode"
)

// Capture returns the visible screen as text.
func (s *server) capture(ctx context.Context, tgt string) (string, error) {
	if err := validTarget(tgt); err != nil {
		return "", err
	}
	return s.run(ctx, "capture-pane", "-p", "-t", tgt)
}

// screen returns the visible screen with its colour and emphasis, for the pane view. `-e` keeps the
// escape sequences that set them and nothing else.
func (s *server) screen(ctx context.Context, tgt string) (string, error) {
	if err := validTarget(tgt); err != nil {
		return "", err
	}
	return s.run(ctx, "capture-pane", "-p", "-e", "-t", tgt)
}

// windowSize reads the size of the window a client of the session shows: its current window, whatever size any
// one client has.
func (s *server) windowSize(ctx context.Context, tgt string) (cols, rows int, err error) {
	if err := validTarget(tgt); err != nil {
		return 0, 0, err
	}
	out, err := s.run(ctx, "display-message", "-p", "-t", tgt, "#{window_width} #{window_height}")
	if err != nil {
		return 0, 0, err
	}
	if _, err := fmt.Sscanf(strings.TrimSpace(out), "%d %d", &cols, &rows); err != nil {
		return 0, 0, fmt.Errorf("tmux answered %q for the window size", strings.TrimSpace(out))
	}
	return cols, rows, nil
}

// historyFormat asks how many lines a pane's history holds now, and how many it keeps.
const historyFormat = "#{history_size} #{history_limit}"

// history reads the newest lines of a pane's scrollback, with their colour and emphasis, and the size and
// limit of the history, in one call, so they read one moment of the pane. Negative lines of capture-pane
// are the history, and -1 is its newest line (https://man.openbsd.org/tmux.1#capture-pane). With no
// history, tmux answers the first line of the screen for that range, so an empty history reads as none.
func (s *server) history(ctx context.Context, tgt string, lines int) (Scrollback, error) {
	if err := validTarget(tgt); err != nil {
		return Scrollback{}, err
	}
	if lines < 1 {
		return Scrollback{}, fmt.Errorf("a read of the history asks for at least one line, not %d", lines)
	}
	out, err := s.run(ctx, "display-message", "-p", "-t", tgt, historyFormat, ";",
		"capture-pane", "-p", "-e", "-S", strconv.Itoa(-lines), "-E", "-1", "-t", tgt)
	if err != nil {
		return Scrollback{}, err
	}
	counts, text, _ := strings.Cut(out, "\n")
	var history Scrollback
	if _, err := fmt.Sscanf(counts, "%d %d", &history.Size, &history.Limit); err != nil {
		return Scrollback{}, fmt.Errorf("tmux answered %q for the history", counts)
	}
	if history.Size > 0 {
		history.Lines = text
	}
	return history, nil
}

// keys sends named keys, each looked up by its name. They follow `--`, so none reads as a flag. A key that
// ends in a semicolon, such as ; or M-;, is sent with the semicolon escaped.
func (s *server) keys(ctx context.Context, tgt string, keys ...string) error {
	if err := validTarget(tgt); err != nil {
		return err
	}
	if len(keys) == 0 {
		return errors.New("no keys to send")
	}
	args := []string{"send-keys", "-t", tgt, "--"}
	for _, key := range keys {
		args = append(args, escapeSemicolon(key))
	}
	_, err := s.run(ctx, args...)
	return err
}

// MaxSendKeysText is the longest text that goes to a pane as one send-keys call. A tmux client's command, with
// its arguments, has to fit one message to the server, about 16 KiB, so a long text cannot travel as an
// argument. The console's server pastes anything over PasteThreshold; the observer's cannot paste, so it
// refuses text over this length.
const MaxSendKeysText = 12 << 10

// PasteThreshold is the length in bytes above which the console's server pastes instead of sending keys,
// well under the message limit.
const PasteThreshold = 4096

// ErrTextTooLong says an observed pane cannot take this much text in one call.
var ErrTextTooLong = errors.New("the text is too long to type into a pane this adapter may not paste into")

// printable turns each CRLF into a line feed and drops every control character but the line feed and the
// tab: the C0 and C1 controls, DEL, and a carriage return that no line feed follows. Text a session wrote can
// hold an escape or another control byte, which a program in the pane would read as keys.
func printable(text string) string {
	text = strings.ReplaceAll(text, "\r\n", "\n")
	return strings.Map(func(r rune) rune {
		if unicode.IsControl(r) && r != '\n' && r != '\t' {
			return -1
		}
		return r
	}, text)
}

// typeKeys sends literal text as keys. A trailing semicolon is sent escaped, as keys sends one.
func (s *server) typeKeys(ctx context.Context, tgt, text string) error {
	if err := validTarget(tgt); err != nil {
		return err
	}
	_, err := s.run(ctx, "send-keys", "-t", tgt, "-l", "--", escapeSemicolon(text))
	return err
}

// clients counts the clients attached to a pane's session.
func (s *server) clients(ctx context.Context, tgt string) (int, error) {
	if err := validTarget(tgt); err != nil {
		return 0, err
	}
	out, err := s.run(ctx, "list-clients", "-t", tgt, "-F", "#{client_name}")
	if err != nil {
		return 0, err
	}
	count := 0
	for line := range strings.SplitSeq(out, "\n") {
		if strings.TrimSpace(line) != "" {
			count++
		}
	}
	return count, nil
}

// fieldSep separates the fields of a listing. tmux 3.6 and later print it as it is, and no name or path holds
// it. tmux 3.4 and 3.5 (Ubuntu 24.04, Debian 13) escape control characters in a listing and print it as the
// four characters \037, which splitFields turns back.
const fieldSep = "\x1f"

// escapedFieldSep is fieldSep as tmux 3.4 and 3.5 print it.
const escapedFieldSep = `\037`

// splitFields splits one line of a listing into its fields, whichever way this tmux prints the separator.
func splitFields(line string) []string {
	if !strings.Contains(line, fieldSep) && strings.Contains(line, escapedFieldSep) {
		line = strings.ReplaceAll(line, escapedFieldSep, fieldSep)
	}
	return strings.Split(line, fieldSep)
}

// The user options that make a managed session recognizable after any restart (terminal.md, "Session naming").
const (
	OptionLane       = "@lab_lane"
	OptionLaunch     = "@lab_launch"
	OptionGeneration = "@lab_generation"
)

// PaneInfo is one pane of a server, as `list-panes -a` reports it.
type PaneInfo struct {
	// Session is the session's name, SessionID its ID (`$<n>`, which a rename does not change), WindowID is `@<n>`,
	// and PaneID is `%<n>`.
	Session   string
	SessionID string
	WindowID  string
	PaneID    string
	// PID is the pane's process, 0 for a dead pane that tmux names none for, and Dead says the process ended and
	// the pane stayed.
	PID  int
	Dead bool
	// TTY is the pane's terminal device, and CurrentPath its process's working directory.
	TTY         string
	CurrentPath string
	// Lane, Launch and Generation are the session's @lab_lane, @lab_launch and @lab_generation options, empty
	// when unset.
	Lane       string
	Launch     string
	Generation string
}

// Target is the `<session>:<window_id>.<pane_id>` form that session rows carry (`tmux_target`).
func (p PaneInfo) Target() string { return p.Session + ":" + p.WindowID + "." + p.PaneID }

var paneListFormat = strings.Join([]string{
	"#{session_name}", "#{window_id}", "#{pane_id}", "#{pane_pid}", "#{pane_dead}", "#{pane_tty}", "#{pane_current_path}",
	"#{" + OptionLane + "}", "#{" + OptionLaunch + "}", "#{" + OptionGeneration + "}", "#{session_id}",
}, fieldSep)

// paneFields is how many fields a line of the pane listing has.
const paneFields = 11

// parsePanes reads the output of `list-panes -a -F paneListFormat`.
func parsePanes(out string) ([]PaneInfo, error) {
	var panes []PaneInfo
	for line := range strings.SplitSeq(strings.TrimRight(out, "\n"), "\n") {
		if line == "" {
			continue
		}
		fields := splitFields(line)
		if len(fields) != paneFields {
			return nil, fmt.Errorf("tmux listed a pane with %d fields, want %d", len(fields), paneFields)
		}
		// tmux 3.8 prints no process for a dead pane, and older tmux prints the one that ended.
		dead := fields[4] == "1"
		pid := 0
		if fields[3] != "" || !dead {
			var err error
			if pid, err = strconv.Atoi(fields[3]); err != nil {
				return nil, fmt.Errorf("tmux listed pane process %q", fields[3])
			}
		}
		panes = append(panes, PaneInfo{
			Session: fields[0], SessionID: fields[10], WindowID: fields[1], PaneID: fields[2], PID: pid, Dead: dead,
			TTY: fields[5], CurrentPath: fields[6], Lane: fields[7], Launch: fields[8], Generation: fields[9],
		})
	}
	return panes, nil
}

// listPanes lists every pane of the server. A server that is not running holds none, which is ErrNotFound.
func (s *server) listPanes(ctx context.Context) ([]PaneInfo, error) {
	out, err := s.run(ctx, "list-panes", "-a", "-F", paneListFormat)
	if err != nil {
		return nil, err
	}
	return parsePanes(out)
}

// SessionInfo is one session of a server.
type SessionInfo struct {
	Terminal              string
	LastAttached, Created int64
	Name                  string
	ID                    string
	Windows               int
	Attached              int
	// Lane, Launch and Generation are the session's @lab_* options, empty when unset.
	Lane       string
	Launch     string
	Generation string
}

var sessionListFormat = strings.Join([]string{
	"#{session_name}", "#{session_id}", "#{session_windows}", "#{session_attached}",
	"#{" + OptionLane + "}", "#{" + OptionLaunch + "}", "#{" + OptionGeneration + "}",
	"#{@lab_terminal}", "#{session_last_attached}", "#{session_created}",
}, fieldSep)

func parseSessions(out string) ([]SessionInfo, error) {
	var sessions []SessionInfo
	for line := range strings.SplitSeq(strings.TrimRight(out, "\n"), "\n") {
		if line == "" {
			continue
		}
		fields := splitFields(line)
		if len(fields) == 7 {
			fields = append(fields, "", "", "")
		}
		if len(fields) != 10 {
			return nil, fmt.Errorf("tmux listed a session with %d fields, want 10", len(fields))
		}
		windows, err := strconv.Atoi(fields[2])
		if err != nil {
			return nil, fmt.Errorf("tmux listed %q windows", fields[2])
		}
		attached, err := strconv.Atoi(fields[3])
		if err != nil {
			return nil, fmt.Errorf("tmux listed %q attached clients", fields[3])
		}
		last, _ := strconv.ParseInt(fields[8], 10, 64)
		created, _ := strconv.ParseInt(fields[9], 10, 64)
		sessions = append(sessions, SessionInfo{Terminal: fields[7], LastAttached: last, Created: created,
			Name: fields[0], ID: fields[1], Windows: windows, Attached: attached,
			Lane: fields[4], Launch: fields[5], Generation: fields[6],
		})
	}
	return sessions, nil
}

func (s *server) listSessions(ctx context.Context) ([]SessionInfo, error) {
	out, err := s.run(ctx, "list-sessions", "-F", sessionListFormat)
	if err != nil {
		return nil, err
	}
	return parseSessions(out)
}

// LaneSession returns the session of a managed lane: the one whose @lab_lane option is the lane ID. This is how atcd
// finds a lane's session whenever it acts on one, never by a name computed from the lane or by the session part of
// a tmux_target that may predate a rename (terminal.md, "Session naming"). A lane has one session; should a crash
// leave two, the one of the newer generation is the lane's.
func LaneSession(sessions []SessionInfo, laneID string) (SessionInfo, bool) {
	var found SessionInfo
	ok := false
	for _, s := range sessions {
		if laneID == "" || s.Lane != laneID {
			continue
		}
		if !ok || generationOf(s.Generation) > generationOf(found.Generation) {
			found, ok = s, true
		}
	}
	return found, ok
}

// LanePane returns the pane of a managed lane's session, found like LaneSession does.
func LanePane(panes []PaneInfo, laneID string) (PaneInfo, bool) {
	var found PaneInfo
	ok := false
	for _, p := range panes {
		if laneID == "" || p.Lane != laneID {
			continue
		}
		if !ok || generationOf(p.Generation) > generationOf(found.Generation) {
			found, ok = p, true
		}
	}
	return found, ok
}

// generationOf reads a @lab_generation option, 0 when it is unset or not a number.
func generationOf(option string) int {
	n, err := strconv.Atoi(option)
	if err != nil {
		return 0
	}
	return n
}
