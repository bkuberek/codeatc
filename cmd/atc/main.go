// Command atc is the CodeATC CLI and MCP server.
//
//	atc status [--json]                  what the daemon of this machine is doing
//	atc send --to <address> <body>       send a message (messaging.md)
//	atc sessions [--json]                the live sessions, their handles and the addresses that reach them
//	atc inbox [--count|--json]           the messages that wait for this session (messaging.md)
//	atc ask, request answer|escalate|cancel
//	                                     owner requests: a question for the owner or the coordinator (owner-requests.md)
//	atc hosts, launch, stop, command, screen, answer,
//	    project                          the coordinator tools as commands (coordinators.md)
//	atc schedule list, show              read the owner's schedules (schedules.md); they change in the browser only
//	atc pause, resume, stop-workers,
//	    hands-off                        the owner's kill switches
//	atc mcp                              serve the MCP tools on standard input and output
//	atc version                          print the version
//
// `atc` talks to the atcd of its own machine over the local socket, ~/.local/state/atcd/atcd.sock, and atcd
// identifies it from the socket's peer credentials.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/bkuberek/codeatc/internal/localapi"
	"github.com/bkuberek/codeatc/internal/version"
)

// Exit statuses of lab.
const (
	exitOK      = 0
	exitFailure = 1
	exitUsage   = 2
)

const usage = `usage:
  atc status [--json]                             what the daemon of this machine is doing
  atc send --to <address> [--reply <id>] <body>   send a message (atc send --help lists the addresses)
  atc sessions [--json]                           the live sessions, their handles and the addresses that reach them
  atc inbox [--count | --json]                    the messages that wait for this session, not yet in a turn
  atc ask --kind <k> --option <o> --option <o> <question>   ask a person a question (atc ask --help)
  atc request answer | escalate | cancel          answer, pass on or cancel an owner request (atc request --help)
  atc progress [--item <id>] [--state <s>] <note> say which item you work on, for the Work view (atc progress --help)
  atc hosts | launch | stop | command | screen | answer | project   the coordinator tools (atc hosts --help lists them)
  atc queue [--project p] | unqueue <id>           list or cancel queued launches
  atc schedule list | show                        read the owner's schedules (atc schedule --help)
  atc pause | resume | stop-workers | hands-off   the owner's kill switches
  atc mcp                                         serve the MCP tools on standard input and output
  atc version                                     print the version
`

func main() {
	os.Exit(run(os.Args[1:], os.Stdin, os.Stdout, os.Stderr, time.Now))
}

// run is atc's command line, and returns the exit status.
func run(args []string, in io.Reader, stdout, stderr io.Writer, now func() time.Time) int {
	if len(args) == 0 {
		_, _ = io.WriteString(stderr, usage)
		return exitUsage
	}
	switch args[0] {
	case "status":
		return status(args[1:], stdout, stderr, now())
	case "send":
		if len(args) == 2 && (args[1] == "-h" || args[1] == "--help" || args[1] == "help") {
			_, _ = io.WriteString(stdout, sendUsage)
			return exitOK
		}
		return send(args[1:], in, stdout, stderr)
	case "sessions":
		return sessions(args[1:], stdout, stderr)
	case "inbox":
		return inbox(args[1:], in, stdout, stderr)
	case "ask":
		return ask(args[1:], in, stdout, stderr)
	case "request":
		return request(args[1:], stdout, stderr)
	case "progress":
		return progress(args[1:], stdout, stderr)
	case "queue", "unqueue":
		return queueCommand(args, stdout, stderr)
	case "schedule":
		return scheduleCommand(args[1:], stdout, stderr, now())
	case "mcp":
		return mcp(args[1:], in, stdout, stderr)
	case "hosts", "launch", "relaunch", "stop", "command", "screen", "answer", "project", "pause", "resume", "stop-workers", "hands-off":
		return coordinate(args, in, stdout, stderr)
	case "version", "-version", "--version":
		_, _ = fmt.Fprintln(stdout, version.String("atc"))
		return exitOK
	case "help", "-h", "-help", "--help":
		_, _ = io.WriteString(stdout, usage)
		return exitOK
	}
	_, _ = fmt.Fprintf(stderr, "atc: unknown command %q\n%s", args[0], usage)
	return exitUsage
}

// status is `atc status`.
func status(args []string, stdout, stderr io.Writer, now time.Time) int {
	flags := flag.NewFlagSet("atc status", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	asJSON := flags.Bool("json", false, "print the status as JSON")
	if err := flags.Parse(args); err != nil || flags.NArg() > 0 {
		_, _ = fmt.Fprintf(stderr, "atc: status takes only --json\n%s", usage)
		return exitUsage
	}
	client, err := localapi.NewDefaultClient()
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "atc: %v\n", err)
		return exitFailure
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	got, err := client.Status(ctx)
	if err != nil {
		if errors.Is(err, localapi.ErrNotRunning) {
			_, _ = fmt.Fprintf(stderr, "atc: atcd is not running on this machine: nothing listens on %s\n", client.Socket())
		} else {
			_, _ = fmt.Fprintf(stderr, "atc: %v\n", err)
		}
		return exitFailure
	}
	if *asJSON {
		encoder := json.NewEncoder(stdout)
		encoder.SetIndent("", "  ")
		_ = encoder.Encode(got)
		return exitOK
	}
	_, _ = io.WriteString(stdout, statusText(got, now))
	return exitOK
}

// statusText renders a status for a person.
func statusText(s localapi.Status, now time.Time) string {
	var b strings.Builder
	started := time.UnixMilli(s.StartedAt)
	fmt.Fprintf(&b, "atcd %s, pid %d, up %s\n", s.Version, s.PID, roundDuration(now.Sub(started)))
	fmt.Fprintf(&b, "machine   %s (%s)\n", s.Machine.Name, s.Machine.ID)
	fmt.Fprintf(&b, "console   %s: %s", s.Console.URL, strings.ReplaceAll(s.Console.State, "_", " "))
	if s.Console.Since > 0 {
		fmt.Fprintf(&b, " since %s", time.UnixMilli(s.Console.Since).Format("15:04:05"))
	}
	if s.Console.Epoch > 0 {
		fmt.Fprintf(&b, ", epoch %d, protocol %d", s.Console.Epoch, s.Console.Protocol)
	}
	b.WriteByte('\n')
	if s.Console.Error != "" {
		fmt.Fprintf(&b, "          %s\n", s.Console.Error)
	}
	if s.Console.LastHeartbeatAt > 0 {
		fmt.Fprintf(&b, "          last heartbeat %s ago\n", roundDuration(now.Sub(time.UnixMilli(s.Console.LastHeartbeatAt))))
	}
	fmt.Fprintf(&b, "events    last %d, confirmed %d, pending %d\n", s.Events.LastSeq, s.Events.Confirmed, s.Events.Pending)
	fmt.Fprintf(&b, "desired   revision %d\n", s.Console.DesiredRev)
	discovery := "discovery not running"
	switch {
	case s.Discovery && s.DiscoveryComplete:
		discovery = "discovery running"
	case s.Discovery:
		discovery = "discovery running, has not read the whole machine yet; see atcd's log"
	}
	fmt.Fprintf(&b, "sessions  %d (%s)\n", s.Sessions, discovery)
	switch {
	case s.OTLP.Listening:
		fmt.Fprintf(&b, "otlp      listening on %s\n", s.OTLP.Addr)
	case s.OTLP.Addr != "":
		fmt.Fprintf(&b, "otlp      not listening (%s)\n", s.OTLP.Addr)
	default:
		b.WriteString("otlp      off\n")
	}
	if len(s.Warnings) > 0 {
		fmt.Fprintf(&b, "warnings  %s\n", strings.Join(s.Warnings, ", "))
	}
	fmt.Fprintf(&b, "caller    %s (pid %d)", s.Caller.Kind, s.Caller.PID)
	if s.Caller.LaneID != "" {
		fmt.Fprintf(&b, ", lane %s", s.Caller.LaneID)
	}
	if s.Caller.Reason != "" {
		fmt.Fprintf(&b, ": %s", s.Caller.Reason)
	}
	b.WriteByte('\n')
	return b.String()
}

// roundDuration shows a duration to the second when it is under an hour, and to the minute after.
func roundDuration(d time.Duration) string {
	if d < 0 {
		d = 0
	}
	if d < time.Hour {
		return d.Round(time.Second).String()
	}
	return d.Round(time.Minute).String()
}
