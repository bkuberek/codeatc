package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"regexp"

	"github.com/bkuberek/codeatc/internal/compat"

	"github.com/bkuberek/codeatc/internal/daemon"
	metrics "github.com/bkuberek/codeatc/internal/daemon/usage"
)

var compactDay = regexp.MustCompile(`^\d{8}$`)

// runBackfill is `atcd backfill`: it runs ccusage for both providers and posts the daily rows to the console
// this machine joined, as the daemon does at enrollment and every night (metrics.md, "Backfill with ccusage").
// With --dry-run it posts nothing and prints the rows it read. It is safe to run again: the console upserts
// each row by its key. It never runs unless the owner asks for it.
func runBackfill(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	flags := flag.NewFlagSet("atcd backfill", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	since := flags.String("since", "", "first day, YYYYMMDD (default: all history)")
	until := flags.String("until", "", "last day, YYYYMMDD (default: today)")
	provider := flags.String("provider", "", "claude or codex (default: both)")
	dryRun := flags.Bool("dry-run", false, "run ccusage and print the rows, but post nothing")
	command := flags.String("ccusage", "", "the absolute path of ccusage (default: $"+envCcusage+", then the tool directories)")
	if err := flags.Parse(args); err != nil {
		_, _ = fmt.Fprintf(stderr, "atcd: %v\n%s", err, usage)
		return daemon.ExitJoinRefused
	}
	if flags.NArg() > 0 {
		_, _ = fmt.Fprintf(stderr, "atcd: backfill takes no arguments\n%s", usage)
		return daemon.ExitJoinRefused
	}
	for name, day := range map[string]string{"--since": *since, "--until": *until} {
		if day != "" && !compactDay.MatchString(day) {
			_, _ = fmt.Fprintf(stderr, "atcd: %s is a day as YYYYMMDD\n", name)
			return daemon.ExitJoinRefused
		}
	}
	req := metrics.Request{Since: *since, Until: *until}
	switch *provider {
	case "":
	case "claude", "codex":
		req.Providers = []string{*provider}
	default:
		_, _ = fmt.Fprintln(stderr, "atcd: --provider is claude or codex")
		return daemon.ExitJoinRefused
	}
	opts := metrics.BackfillOptions{Command: *command}
	if opts.Command == "" {
		opts.Command = ccusageCommand(compat.Getenv)
	}
	if opts.Command == "" {
		_, _ = fmt.Fprintf(stderr, "atcd: ccusage was not found; give --ccusage or set %s to its absolute path\n", envCcusage)
		return daemon.ExitFailure
	}
	if !*dryRun {
		paths, err := daemon.DefaultPaths()
		if err != nil {
			return fail(stderr, &daemon.ExitError{Code: daemon.ExitFailure, Err: err})
		}
		opts.Post = metrics.ConsolePoster(paths)
	}
	posted, rows, err := metrics.RunBackfill(ctx, opts, req)
	if err != nil {
		return fail(stderr, &daemon.ExitError{Code: daemon.ExitFailure, Err: err})
	}
	if *dryRun {
		encoder := json.NewEncoder(stdout)
		encoder.SetIndent("", "  ")
		if err := encoder.Encode(rows); err != nil {
			return fail(stderr, err)
		}
		_, _ = fmt.Fprintf(stderr, "dry run: %d daily rows read, none posted\n", len(rows))
		return daemon.ExitOK
	}
	_, _ = fmt.Fprintf(stdout, "posted %d daily rows\n", posted)
	return daemon.ExitOK
}
