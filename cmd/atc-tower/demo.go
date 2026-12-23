package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"log/slog"

	"github.com/bkuberek/codeatc/internal/demo"
	"github.com/bkuberek/codeatc/internal/setup"
)

// demoCommand runs `atc-tower demo` (demo.md, "Command") until it is interrupted.
func demoCommand(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("atc-tower demo", flag.ContinueOnError)
	listen := fs.String("listen", demo.DefaultListen, "the console's loopback address, port 18000 or above")
	dir := fs.String("dir", "", "the demo's directory (default atc-demo in the temporary directory)")
	seed := fs.Uint64("seed", 1, "the seed of the invented history")
	zone := fs.String("zone", demo.DefaultZone, "the console's time zone")
	keep := fs.Bool("keep", false, "leave the directory in place when the demo stops")
	verbose := fs.Bool("verbose", false, "log what the console, the machines and the director do")
	if code, done := setup.ParseFlags(fs, "atc-tower demo [flags]", args, stdout, stderr); done {
		return code
	}
	if fs.NArg() > 0 {
		fmt.Fprintf(stderr, "atc-tower: demo takes flags only, not %q\n", fs.Arg(0))
		return exitUsage
	}
	level := slog.LevelWarn
	if *verbose {
		level = slog.LevelInfo
	}
	opts := demo.Options{
		Listen: *listen, Dir: *dir, Seed: *seed, Zone: *zone, Keep: *keep,
		Logger: slog.New(slog.NewTextHandler(stderr, &slog.HandlerOptions{Level: level})),
		Ready: func(info demo.Info) {
			fmt.Fprintf(stdout, "CodeATC demo running at %s\nowner token: %s\ndirectory:   %s\nPress Ctrl-C to stop; the directory is removed.\n",
				info.URL, info.Token, info.Dir)
		},
	}
	if err := demo.Run(ctx, opts); err != nil {
		fmt.Fprintf(stderr, "atc-tower: demo: %v\n", err)
		return exitFatal
	}
	return exitOK
}
