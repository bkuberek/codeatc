package main

import (
	"context"
	"encoding/hex"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strconv"
	"strings"

	"github.com/bkuberek/codeatc/internal/fixtures/capture"
)

// runFixtures runs `atcd fixtures <command>`. The only command is capture, which the owner runs on each
// machine; nothing captures remotely (session-discovery.md, "Test fixtures").
func runFixtures(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 || args[0] != "capture" {
		_, _ = fmt.Fprintln(stderr, "usage: atcd fixtures capture --provider <claude|codex> --case <name> --out <dir> (--pid <claude pid> | --thread <thread id> [--client-pid <pid>])")
		return 2
	}
	opts, err := parseCapture(args[1:], stderr)
	if errors.Is(err, flag.ErrHelp) {
		return 0
	}
	if err != nil {
		_, _ = fmt.Fprintln(stderr, "atcd fixtures capture:", err)
		return 2
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	res, err := capture.Run(ctx, opts)
	if err != nil {
		_, _ = fmt.Fprintln(stderr, "atcd fixtures capture:", err)
		return 1
	}
	_, _ = fmt.Fprintf(stdout, "captured %s: %s\n", opts.Case, strings.Join(res.Files, ", "))
	return 0
}

// parseCapture reads the flags of `atcd fixtures capture`. ATC_FIXTURE_KEY (hex) keeps the fake IDs of the
// cases of one session consistent, and ATC_FIXTURE_SHIFT_DAYS changes the shift of every time. Unset the key
// afterwards: it is not written anywhere.
func parseCapture(args []string, stderr io.Writer) (capture.Options, error) {
	var opts capture.Options
	fs := flag.NewFlagSet("atcd fixtures capture", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.StringVar(&opts.Provider, "provider", "", "claude or codex")
	fs.StringVar(&opts.Case, "case", "", "name of the case, such as idle or waiting-permission")
	fs.StringVar(&opts.Out, "out", "", "directory to write, testdata/fixtures/<provider>/<version>/<os>/<case>/")
	fs.IntVar(&opts.PID, "pid", 0, "the claude process (Claude captures)")
	fs.StringVar(&opts.Thread, "thread", "", "the thread ID (Codex captures)")
	fs.IntVar(&opts.ClientPID, "client-pid", 0, "a Codex TUI attached to the shared daemon (Codex captures)")
	fs.IntVar(&opts.Lines, "lines", capture.DefaultLines, "how many of the last lines of the transcript or rollout to keep")
	fs.StringVar(&opts.Note, "note", "", "what the session was doing")
	if err := fs.Parse(args); err != nil {
		return opts, err
	}
	if fs.NArg() > 0 {
		return opts, fmt.Errorf("unexpected argument %q", fs.Arg(0))
	}
	if key := os.Getenv("ATC_FIXTURE_KEY"); key != "" {
		decoded, err := hex.DecodeString(key)
		if err != nil || len(decoded) < 16 {
			return opts, errors.New("ATC_FIXTURE_KEY is at least 16 bytes in hex")
		}
		opts.Key = decoded
	}
	if days := os.Getenv("ATC_FIXTURE_SHIFT_DAYS"); days != "" {
		n, err := strconv.Atoi(days)
		if err != nil {
			return opts, errors.New("ATC_FIXTURE_SHIFT_DAYS is a number of days")
		}
		opts.ShiftDays = n
	}
	return opts, nil
}
