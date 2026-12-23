package tmux

import "context"

// RunOnObserver runs raw tmux arguments through the observer's guard, for tests of the guard.
func RunOnObserver(ctx context.Context, o *Observer, args ...string) (string, error) {
	return o.run(ctx, args...)
}

// RunOnConsole runs raw tmux arguments on the console's server, for tests that read its settings.
func RunOnConsole(ctx context.Context, c *Console, args ...string) (string, error) {
	return c.run(ctx, args...)
}

// The parsers and helpers, for table tests.
var (
	ParsePane       = parsePane
	ParsePanes      = parsePanes
	ParseSessions   = parseSessions
	EscapeSemicolon = escapeSemicolon
	Printable       = printable
	WithoutTmuxVars = withoutTmuxVars
	FieldSep        = fieldSep
)
