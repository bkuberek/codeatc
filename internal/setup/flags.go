package setup

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"strings"
)

// ParseFlags parses args with fs as the flag package does on its own, with the exit status returned instead of
// taken: -h or --help writes the usage line and the flags to stdout and returns ExitOK; an unknown flag or a bad
// value writes the error, the usage line and the flags to stderr and returns ExitUsage. done says that the command
// ends here with code. The flag set's own output is not used, so it writes nothing else.
func ParseFlags(fs *flag.FlagSet, synopsis string, args []string, stdout, stderr io.Writer) (code int, done bool) {
	fs.SetOutput(io.Discard)
	fs.Usage = func() {}
	err := fs.Parse(args)
	switch {
	case err == nil:
		return ExitOK, false
	case errors.Is(err, flag.ErrHelp):
		_, _ = io.WriteString(stdout, FlagUsage(fs, synopsis))
		return ExitOK, true
	}
	_, _ = fmt.Fprintf(stderr, "%s: %v\n%s", fs.Name(), err, FlagUsage(fs, synopsis))
	return ExitUsage, true
}

// FlagUsage is the usage line and the flags of fs, as the flag package prints them.
func FlagUsage(fs *flag.FlagSet, synopsis string) string {
	var b strings.Builder
	b.WriteString("usage: " + synopsis + "\n")
	has := false
	fs.VisitAll(func(*flag.Flag) { has = true })
	if has {
		b.WriteString("\nflags:\n")
		fs.SetOutput(&b)
		fs.PrintDefaults()
		fs.SetOutput(io.Discard)
	}
	return b.String()
}
