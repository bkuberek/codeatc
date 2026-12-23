package actor

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"golang.org/x/sys/unix"
)

// ANSI styles of the actors' panes.
const (
	reset  = "\033[0m"
	bold   = "\033[1m"
	dim    = "\033[2m"
	red    = "\033[31m"
	green  = "\033[32m"
	yellow = "\033[33m"
	blue   = "\033[34m"
	purple = "\033[35m"
	cyan   = "\033[36m"
	gray   = "\033[90m"
	orange = "\033[38;5;209m"
)

// screen draws an invented agent interface: a banner, prompts, answers, tool calls and diffs, and an input box at
// the bottom while the session is idle. It looks like a terminal agent without copying any one CLI.
type screen struct {
	mu       sync.Mutex
	w        io.Writer
	provider string
	// boxed is how many lines the input box at the bottom takes, 0 when none is drawn.
	boxed int
}

func newScreen(w io.Writer, provider string) *screen { return &screen{w: w, provider: provider} }

// width is the pane's width, 100 when it cannot be read.
func (s *screen) width() int {
	if f, ok := s.w.(*os.File); ok {
		if ws, err := unix.IoctlGetWinsize(int(f.Fd()), unix.TIOCGWINSZ); err == nil && ws.Col > 20 {
			return int(ws.Col)
		}
	}
	return 100
}

// accent is the provider's colour.
func (s *screen) accent() string {
	if s.provider == "codex" {
		return cyan
	}
	return orange
}

// unbox erases the input box, so that output goes where it was.
func (s *screen) unbox() {
	if s.boxed > 0 {
		fmt.Fprintf(s.w, "\033[%dA\r\033[J", s.boxed)
		s.boxed = 0
	}
}

func (s *screen) printf(format string, args ...any) {
	s.unbox()
	text := fmt.Sprintf(format, args...)
	fmt.Fprint(s.w, strings.ReplaceAll(text, "\n", "\r\n"))
}

func (s *screen) clear() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.boxed = 0
	fmt.Fprint(s.w, "\033[2J\033[H")
}

func (s *screen) banner(cwd, model, name string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	title := "Claude Code (demo)"
	if s.provider == "codex" {
		title = "Codex (demo)"
	}
	if model == "" {
		model = map[string]string{"claude": "opus", "codex": "gpt-5.5"}[s.provider]
	}
	w := min(s.width()-2, 76)
	s.printf("%s╭%s╮%s\n", s.accent(), strings.Repeat("─", w), reset)
	row := func(text string, visible int) {
		s.printf("%s│%s %s%s%s│%s\n", s.accent(), reset, text, strings.Repeat(" ", max(0, w-1-visible)), s.accent(), reset)
	}
	row(bold+"✻ "+title+reset, len([]rune(title))+2)
	row("", 0)
	line := "model: " + model
	if name != "" {
		line += "   session: " + name
	}
	row(gray+line+reset, len([]rune(line)))
	dir := "cwd: " + tildeHome(cwd)
	row(gray+dir+reset, len([]rune(dir)))
	s.printf("%s╰%s╯%s\n\n", s.accent(), strings.Repeat("─", w), reset)
}

func tildeHome(path string) string {
	home := os.Getenv("HOME")
	if home != "" && strings.HasPrefix(path, home+string(filepath.Separator)) {
		return "~" + path[len(home):]
	}
	return path
}

func (s *screen) userPrompt(text string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.printf("%s>%s %s%s%s\n\n", gray, reset, bold, text, reset)
}

// message shows a message the session received: the header atc puts first dimmed, the body as a prompt.
func (s *screen) message(text string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	lines := strings.Split(text, "\n")
	for i, line := range lines {
		switch {
		case i == 0 && len(lines) > 1:
			s.printf("%s>%s %s%s%s\n", gray, reset, gray, line, reset)
		case strings.HasPrefix(line, "Reply with:"):
			s.printf("  %s%s%s\n", gray, line, reset)
		case i == 0:
			s.printf("%s>%s %s%s%s\n", gray, reset, bold, line, reset)
		default:
			s.printf("  %s%s%s\n", bold, line, reset)
		}
	}
	s.printf("\n")
}

func (s *screen) say(text string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i, line := range strings.Split(text, "\n") {
		if i == 0 {
			s.printf("%s●%s %s\n", s.accent(), reset, line)
		} else {
			s.printf("  %s\n", line)
		}
	}
	s.printf("\n")
}

func (s *screen) lines(text string) {
	if text == "" {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.printf("%s\n", text)
}

func (s *screen) tool(title, result string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.printf("%s●%s %s%s%s\n", green, reset, bold, title, reset)
	for i, line := range strings.Split(strings.TrimRight(result, "\n"), "\n") {
		if line == "" && i == 0 {
			continue
		}
		var lead string
		if i == 0 {
			lead = "  ⎿ "
		} else {
			lead = "    "
		}
		s.printf("%s%s%s%s\n", gray, lead, line, reset)
	}
	s.printf("\n")
}

func (s *screen) diff(file, body string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.printf("%s●%s %sUpdate%s(%s)\n", green, reset, bold, reset, file)
	for _, line := range strings.Split(strings.TrimRight(body, "\n"), "\n") {
		switch {
		case strings.HasPrefix(line, "+"):
			s.printf("    %s%s%s\n", green, line, reset)
		case strings.HasPrefix(line, "-"):
			s.printf("    %s%s%s\n", red, line, reset)
		default:
			s.printf("    %s%s%s\n", gray, line, reset)
		}
	}
	s.printf("\n")
}

// spin shows a spinner line with text for d, with a counter of seconds and tokens as an agent at work shows.
func (s *screen) spin(ctx context.Context, text string, d time.Duration) {
	frames := []string{"✶", "✸", "✹", "✺", "✹", "✷"}
	start := time.Now()
	tick := time.NewTicker(150 * time.Millisecond)
	defer tick.Stop()
	for i := 0; ; i++ {
		elapsed := time.Since(start)
		s.mu.Lock()
		s.unbox()
		tokens := 180 + int(elapsed.Milliseconds()/9)
		// The line never wraps, so that the carriage return redraws all of it, however narrow a browser made the pane.
		room := s.width() - 1
		head := clip(frames[i%len(frames)]+" "+text+"…", room)
		tail := clip(fmt.Sprintf(" (%ds · ↓ %s tokens · esc to interrupt)", int(elapsed.Seconds()), formatTokens(tokens)), room-len([]rune(head)))
		fmt.Fprintf(s.w, "\r\033[K%s%s%s%s%s%s", s.accent(), head, reset, gray, tail, reset)
		s.mu.Unlock()
		if elapsed >= d {
			break
		}
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
	s.mu.Lock()
	fmt.Fprint(s.w, "\r\033[K")
	s.mu.Unlock()
}

// clip keeps the first n runes of text.
func clip(text string, n int) string {
	r := []rune(text)
	if n <= 0 {
		return ""
	}
	if len(r) > n {
		return string(r[:n])
	}
	return text
}

func formatTokens(n int) string {
	if n >= 1000 {
		return fmt.Sprintf("%.1fk", float64(n)/1000)
	}
	return fmt.Sprint(n)
}

// idle draws the input box at the bottom of the output.
func (s *screen) idle() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.unbox()
	w := min(s.width()-2, 76)
	fmt.Fprintf(s.w, "%s╭%s╮%s\r\n", gray, strings.Repeat("─", w), reset)
	fmt.Fprintf(s.w, "%s│%s > %s%s│%s\r\n", gray, reset, strings.Repeat(" ", w-3), gray, reset)
	fmt.Fprintf(s.w, "%s╰%s╯%s\r\n", gray, strings.Repeat("─", w), reset)
	hint := "  ? for shortcuts"
	if s.provider == "claude" {
		hint = "  ⏵⏵ bypass permissions on · ? for shortcuts"
	}
	fmt.Fprintf(s.w, "%s%s%s", gray, hint, reset)
	s.boxed = 3
	// The cursor rests on the hint line; unbox moves up over the box and clears from there.
	fmt.Fprint(s.w, "\r")
}
