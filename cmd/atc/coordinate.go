package main

import (
	"cmp"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"maps"
	"os"
	"slices"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/bkuberek/codeatc/internal/localapi"
	"github.com/bkuberek/codeatc/internal/protocol"
)

// coordinateUsage is the usage of the coordinator commands, which are the MCP tools of coordinators.md as commands,
// and the owner's kill switches.
const coordinateUsage = `usage:
  atc hosts [--json]                                          the machines, their state and subscription headroom
  atc launch [--machine <m>|auto] --provider claude|codex [--project <slug>] [--repository <slug>] [--issue <id>]
             [--branch <b>] [--name <n>] [--model <m>] [--effort <value>] [--permission-mode <value>] [--mode worktree|checkout|directory] [--dir <path>]
             [--folder <slug>] [--folders <slug>]... [--add-dir <path>]... [--codex-config <key>=<value>]...
             [--role <slug> [--for-lane <session>]] [--stream <slug> [--lead]] [--json] <prompt> | -
                                                              start a worker (a coordinator's own project, and the
                                                              project's home repository, by default) on the machine
                                                              named, or with --machine auto or none on the allowed
                                                              machine with the most room; --folder runs it
                                                              in a folder of the project, --folders gives it one,
                                                              --add-dir gives the CLI an extra directory, --codex-config
                                                              an allowlisted Codex setting (project_root_markers=.git,go.mod),
                                                              --permission-mode the provider's permission mode (a
                                                              coordinator's is the project's or a narrower one);
                                                              --role starts a session of an on-demand role instead, in
                                                              the role's home, on its machine and provider unless named,
                                                              Coordinator chooses roles select an eligible machine when omitted;
                                                              --for-lane naming the session whose work it serves;
                                                              --stream launches into one of the project's streams;
                                                              --lead starts the stream's on-demand lead instead;
                                                              --queue waits for room, --ttl 30m bounds the wait
  atc relaunch [--json] [--resume] [--launch-id <id>] <session> [<prompt>...]
                                                              relaunch an ended worker you launched (atc relaunch -h)
  atc stop [--kill] [--confirm-observed] [--json] <session>   stop a session
  atc command [--json] [--when-idle [--timeout <dur>]] <session> /compact|/clear|/new|/rename [<instructions or name>...]
                                                              type a slash command, or use <session> --clear to clear input (a
                                                              coordinator's own project): at once, refused as busy
                                                              unless the worker is idle; with --when-idle, queued
                                                              and typed the moment the worker reaches its prompt,
                                                              before its messages (one per worker, a newer one
                                                              replaces it; --timeout 30m by default, 24h at most;
                                                              not with /rename, which is typed at once). Your own
                                                              lane is always queued until you are idle.
                                                              Instructions only with /compact on Claude Code, and
                                                              the new name with /rename; /clear is /new on Codex
  atc screen [--json] [-lines N] <session>                    the bottom lines of a worker's screen: the question or
                                                              dialog it waits on (a coordinator's own project)
  atc answer [--json] [-key K] [-enter] <session> [<text>...]
                                                              answer a worker that waits on input: keys (Down,
                                                              Enter, Escape, 1, y), or a line of text with -enter
  atc project [--json] [<slug>]                               a project's settings and limits
  atc pause <project>                                         the owner's pause switch
  atc stop-workers <project>                                  stop every worker of a project
  atc hands-off on                                            pause every coordinator
  atc resume <project> | atc hands-off off                    refused: resume a project and turn hands-off off
                                                              in the console's page

A <session> is a handle (codeatc-worker-3 or handle:codeatc-worker-3) or a lane ID (the ULID, or lane:<id>);
` + "`atc sessions`" + ` lists both.
`

// laneArg reads the session a command names, which is a lane ID or a handle (terminal.md, "Session handles",
// Resolving): lane:<id> and a bare ULID are a lane ID, handle:<h> and any other value a handle. The console resolves
// the value, so a lane ID goes as the ID and a handle as the bare handle. A value that names neither goes as it is
// and the command's validation refuses it.
func laneArg(value string) string {
	ref, err := protocol.ParseLaneRef(value)
	switch {
	case err != nil:
		return strings.TrimSpace(value)
	case ref.Handle != "":
		return ref.Handle
	}
	return ref.LaneID
}

// commandTimeout bounds one coordinator command.
const commandTimeout = 30 * time.Second

// withClient runs a command's call against the local atcd, and prints a failure the way every command does.
func withClient(stderr io.Writer, call func(ctx context.Context, client *localapi.Client) error) int {
	client, err := localapi.NewDefaultClient()
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "atc: %v\n", err)
		return exitFailure
	}
	ctx, cancel := context.WithTimeout(context.Background(), commandTimeout)
	defer cancel()
	if err := call(ctx, client); err != nil {
		_, _ = fmt.Fprintf(stderr, "atc: %s\n", describeError(client, err))
		return exitFailure
	}
	return exitOK
}

// printJSON writes an answer as indented JSON.
func printJSON(stdout io.Writer, v any) {
	encoder := json.NewEncoder(stdout)
	encoder.SetIndent("", "  ")
	_ = encoder.Encode(v)
}

// usageError prints a command line mistake and the usage.
func usageError(stderr io.Writer, err error) int {
	_, _ = fmt.Fprintf(stderr, "atc: %v\n%s", err, coordinateUsage)
	return exitUsage
}

// hostsCommand is `atc hosts`.
func hostsCommand(args []string, stdout, stderr io.Writer) int {
	flags := flag.NewFlagSet("atc hosts", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	asJSON := flags.Bool("json", false, "print the hosts as JSON")
	if err := flags.Parse(args); err != nil || flags.NArg() > 0 {
		return usageError(stderr, fmt.Errorf("hosts takes only --json"))
	}
	return withClient(stderr, func(ctx context.Context, client *localapi.Client) error {
		hosts, err := client.Hosts(ctx)
		if err != nil {
			return err
		}
		if *asJSON {
			printJSON(stdout, hosts)
			return nil
		}
		_, err = io.WriteString(stdout, hostsText(hosts))
		return err
	})
}

// hostsText renders the hosts as a table, with what blocks each below it.
func hostsText(h protocol.Hosts) string {
	var b strings.Builder
	if h.HandsOff {
		b.WriteString("hands-off is on: every coordinator is paused\n")
	}
	table := tabwriter.NewWriter(&b, 0, 4, 2, ' ', 0)
	_, _ = fmt.Fprintln(table, "MACHINE\tSTATUS\tWORKERS\tSESSIONS\tMEMORY\tWORKTREES\tPROVIDERS")
	for _, host := range h.Hosts {
		memory := host.MemoryPressure
		if host.MemoryAvailableBytes > 0 {
			memory += fmt.Sprintf(" %.1f GiB free", float64(host.MemoryAvailableBytes)/(1<<30))
		}
		var providers []string
		for _, p := range host.Providers {
			text := p.Provider + " " + p.SignIn
			if p.SubscriptionName != "" {
				text += " [" + p.SubscriptionName + "]"
			}
			for _, w := range p.Windows {
				if w.UsedPct != nil {
					text += fmt.Sprintf(" %s %.0f%%", w.Window, *w.UsedPct)
					if w.EvenPct != nil {
						// The pace: where use would be now on an even pace through the window.
						text += fmt.Sprintf(" (pace %.0f%%)", *w.EvenPct)
					}
				}
			}
			providers = append(providers, text)
		}
		_, _ = fmt.Fprintf(table, "%s\t%s\t%d/%d\t%d\t%s\t%s\t%s\n", host.Name, host.Status, host.Workers, host.WorkerCap,
			host.LiveSessions, memory, worktreesText(host.Worktrees), strings.Join(providers, "; "))
	}
	_ = table.Flush()
	for _, host := range h.Hosts {
		if len(host.Blocked) > 0 {
			fmt.Fprintf(&b, "%s takes no worker: %s\n", host.Name, strings.Join(host.Blocked, "; "))
		}
	}
	for _, host := range h.Hosts {
		if host.OverFairShare {
			fmt.Fprintf(&b, "%s is over its fair share: %d sessions against a share of %.1f; launch with --machine auto\n",
				host.Name, host.CapCounted, host.FairShare)
		}
	}
	return b.String()
}

// worktreesText is the WORKTREES cell of atc hosts: how many worktrees the machine keeps and their size, "at least"
// when the count ran out of time, and "-" before the machine reported one.
func worktreesText(w *protocol.WorktreeUsage) string {
	if w == nil {
		return "-"
	}
	text := fmt.Sprintf("%d, %.1f GiB", w.Count, float64(w.Bytes)/(1<<30))
	if w.Partial {
		text = "at least " + text
	}
	return text
}

// launchCommand is `atc launch`.
func launchCommand(args []string, in io.Reader, stdout, stderr io.Writer) int {
	flags := flag.NewFlagSet("atc launch", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	var req protocol.LabLaunch
	flags.BoolVar(&req.Queue, "queue", false, "queue if temporarily blocked")
	flags.StringVar(&req.TTL, "ttl", "", "with --queue: 1m to 24h, default 30m")
	flags.StringVar(&req.Machine, "machine", "", "the machine, or auto (the default) for the allowed machine with the most room; a role keeps its own machine unless named (hosts shows capacity, sign-in and windows)")
	flags.StringVar(&req.Provider, "provider", "", "claude or codex")
	flags.StringVar(&req.Project, "project", "", "the project's slug")
	flags.StringVar(&req.Repository, "repository", "", "the repository's slug; the project's home repository when absent")
	flags.StringVar(&req.IssueRef, "issue", "", "the issue in the project tracker")
	flags.StringVar(&req.Branch, "branch", "", "the worktree's branch")
	flags.StringVar(&req.Name, "name", "", "the session's name, which Claude Code shows and Remote Control uses")
	flags.StringVar(&req.Model, "model", "", "the model, when not the CLI's default")
	flags.StringVar(&req.PermissionMode, "permission-mode", "", "provider permission mode: Claude default/acceptEdits/auto/manual/dontAsk/plan/bypassPermissions; Codex default/full_auto/bypass/approve_for_me or sandbox:approval (read-only/workspace-write/danger-full-access and on-request/never); a coordinator's equals or narrows the project's")
	flags.StringVar(&req.Effort, "effort", "", "the effort, when not the CLI's default")
	flags.StringVar(&req.Tier, "tier", "", "light, standard or deep: the project's tier to take the model and effort from; the default tier when absent")
	flags.StringVar(&req.TierReason, "tier-reason", "", "one line on why this tier")
	flags.StringVar(&req.Escalates, "escalates", "", "the failed attempt (handle or lane ID) this launch escalates: its tier must be above that attempt's")
	findingsFile := flags.String("findings-file", "", "with --escalates: a file of what the failed attempt tried, what failed and the last review's points (at most 3 KB)")
	flags.StringVar(&req.Mode, "mode", "", "worktree, checkout or directory")
	flags.StringVar(&req.Directory, "dir", "", "the working directory, an absolute path on the machine (implies -mode directory)")
	flags.StringVar(&req.Folder, "folder", "", "a folder of the project, by slug: the session runs in it")
	folders := stringList{flag: "--folders"}
	flags.Var(&folders, "folders", "a folder of the project to give the session, by slug (repeatable)")
	flags.StringVar(&req.Role, "role", "", "an on-demand role of the project, by slug: launch a session of it instead of a worker")
	flags.StringVar(&req.ForLane, "for-lane", "", "with --role: the session (handle or lane ID) whose work it serves")
	flags.StringVar(&req.Stream, "stream", "", "a stream of the project, by slug: the session works for it and reports to its address")
	flags.BoolVar(&req.Lead, "lead", false, "with --stream: launch the stream's on-demand lead instead of a worker")
	options := launchOptionFlags(flags)
	asJSON := flags.Bool("json", false, "print the answer as JSON")
	words, err := parseInterspersed(flags, args)
	if err != nil {
		return usageError(stderr, err)
	}
	opts, err := options()
	if err != nil {
		return usageError(stderr, err)
	}
	req.AddDirs, req.CodexConfig, req.Folders = opts.AddDirs, opts.CodexConfig, folders.values
	if *findingsFile != "" {
		findings, err := os.ReadFile(*findingsFile)
		if err != nil {
			return usageError(stderr, fmt.Errorf("--findings-file: %w", err))
		}
		req.Findings = string(findings)
	}
	if req.Prompt, err = bodyOf(words, in); err != nil {
		return usageError(stderr, fmt.Errorf("a launch needs an opening prompt: %w", err))
	}
	req.LaunchID = protocol.NewULID()
	if err := req.Validate(); err != nil {
		return usageError(stderr, err)
	}
	return withClient(stderr, func(ctx context.Context, client *localapi.Client) error {
		reply, err := client.Launch(ctx, req)
		if err != nil {
			return err
		}
		if *asJSON {
			printJSON(stdout, reply)
			return nil
		}
		_, err = io.WriteString(stdout, launchText(reply))
		return err
	})
}

// stopCommand is `atc stop`.
func stopCommand(args []string, stdout, stderr io.Writer) int {
	flags := flag.NewFlagSet("atc stop", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	kill := flags.Bool("kill", false, "SIGKILL at once")
	confirmed := flags.Bool("confirm-observed", false, "stop a session the console did not launch")
	asJSON := flags.Bool("json", false, "print the answer as JSON")
	words, err := parseInterspersed(flags, args)
	if err != nil || len(words) != 1 {
		return usageError(stderr, fmt.Errorf("stop takes one session: its handle or its lane ID"))
	}
	req := protocol.LabStop{LaneID: laneArg(words[0]), ObservedConfirmed: *confirmed}
	if *kill {
		req.Mode = protocol.StopKill
	}
	if err := req.Validate(); err != nil {
		return usageError(stderr, err)
	}
	return withClient(stderr, func(ctx context.Context, client *localapi.Client) error {
		reply, err := client.Stop(ctx, req)
		if err != nil {
			return err
		}
		if *asJSON {
			printJSON(stdout, reply)
			return nil
		}
		_, err = io.WriteString(stdout, stopText(reply))
		return err
	})
}

// commandCommand is `atc command`: the words after the command are its instructions.
func commandCommand(args []string, stdout, stderr io.Writer) int {
	flags := flag.NewFlagSet("atc command", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	asJSON := flags.Bool("json", false, "print the answer as JSON")
	clearInput := flags.Bool("clear", false, "clear idle worker input without sending Enter")
	whenIdle := flags.Bool("when-idle", false, "queue the command until the worker is at its prompt")
	timeout := flags.Duration("timeout", 0, "how long a command queued with --when-idle waits")
	words, err := parseInterspersed(flags, args)
	if err != nil {
		return usageError(stderr, err)
	}
	if len(words) < 1 || (!*clearInput && len(words) < 2) {
		return usageError(stderr, fmt.Errorf("command takes a session (its handle or its lane ID) and a command, then the command's instructions"))
	}
	req := protocol.LabCommand{
		LaneID: laneArg(words[0]), Clear: *clearInput,
		WhenIdle: *whenIdle, TimeoutMs: timeout.Milliseconds(),
	}
	if len(words) > 1 {
		req.Command = words[1]
		req.Instructions = strings.Join(words[2:], " ")
	}
	if *timeout > 0 {
		// A timeout under a millisecond is still one given, which Validate refuses as too short.
		req.TimeoutMs = max(req.TimeoutMs, 1)
	}
	if err := req.Validate(); err != nil {
		return usageError(stderr, err)
	}
	return withClient(stderr, func(ctx context.Context, client *localapi.Client) error {
		reply, err := client.Command(ctx, req)
		if err != nil {
			return err
		}
		if *asJSON {
			printJSON(stdout, reply)
			return nil
		}
		_, err = io.WriteString(stdout, commandText(reply))
		return err
	})
}

// screenCommand is `atc screen`.
func screenCommand(args []string, stdout, stderr io.Writer) int {
	flags := flag.NewFlagSet("atc screen", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	var req protocol.LabScreen
	flags.IntVar(&req.Lines, "lines", 0, "how many lines of the bottom of the screen; 60 by default")
	asJSON := flags.Bool("json", false, "print the answer as JSON")
	words, err := parseInterspersed(flags, args)
	if err != nil || len(words) != 1 {
		return usageError(stderr, fmt.Errorf("screen takes one session: its handle or its lane ID"))
	}
	req.LaneID = laneArg(words[0])
	if err := req.Validate(); err != nil {
		return usageError(stderr, err)
	}
	return withClient(stderr, func(ctx context.Context, client *localapi.Client) error {
		reply, err := client.Screen(ctx, req)
		if err != nil {
			return err
		}
		if *asJSON {
			printJSON(stdout, reply)
			return nil
		}
		_, err = io.WriteString(stdout, reply.Lines+"\n")
		return err
	})
}

// answerCommand is `atc answer`: the words after the session are the text to type.
func answerCommand(args []string, stdout, stderr io.Writer) int {
	flags := flag.NewFlagSet("atc answer", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	var req protocol.LabAnswer
	flags.StringVar(&req.Key, "key", "", "the keys to press, such as Down, Enter, Escape, 1 or y")
	flags.BoolVar(&req.Enter, "enter", false, "press Enter after the text")
	asJSON := flags.Bool("json", false, "print the answer as JSON")
	words, err := parseInterspersed(flags, args)
	if err != nil || len(words) < 1 {
		return usageError(stderr, fmt.Errorf("answer takes a session (its handle or its lane ID), then the text to type or -key"))
	}
	req.LaneID, req.Text = laneArg(words[0]), strings.Join(words[1:], " ")
	if err := req.Validate(); err != nil {
		return usageError(stderr, err)
	}
	return withClient(stderr, func(ctx context.Context, client *localapi.Client) error {
		reply, err := client.Answer(ctx, req)
		if err != nil {
			return err
		}
		if *asJSON {
			printJSON(stdout, reply)
			return nil
		}
		_, err = io.WriteString(stdout, answerText(req, reply))
		return err
	})
}

// projectCommand is `atc project`.
func projectCommand(args []string, stdout, stderr io.Writer) int {
	flags := flag.NewFlagSet("atc project", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	asJSON := flags.Bool("json", false, "print the settings as JSON")
	words, err := parseInterspersed(flags, args)
	if err != nil || len(words) > 1 {
		return usageError(stderr, fmt.Errorf("project takes at most one project slug"))
	}
	slug := ""
	if len(words) == 1 {
		slug = words[0]
	}
	return withClient(stderr, func(ctx context.Context, client *localapi.Client) error {
		settings, err := client.Project(ctx, slug)
		if err != nil {
			return err
		}
		if *asJSON {
			printJSON(stdout, settings)
			return nil
		}
		_, err = io.WriteString(stdout, projectText(settings))
		return err
	})
}

// projectText renders a project's settings for a person.
func projectText(p protocol.ProjectSettings) string {
	var b strings.Builder
	state := p.Autonomy
	if p.Paused {
		state += ", paused"
	}
	if p.HandsOff {
		state += ", hands-off"
	}
	fmt.Fprintf(&b, "project      %s (%s), %s\n", p.Slug, p.Name, state)
	for _, r := range p.Repositories {
		home := ""
		if r.Home {
			home = ", home"
		}
		fmt.Fprintf(&b, "repository   %s: %s (%s%s)\n", r.Slug, r.RepoURL, r.DefaultBranch, home)
		for _, c := range r.Checkouts {
			fmt.Fprintf(&b, "  checkout   %s: %s\n", c.Machine, c.Path)
		}
	}
	if len(p.Repositories) == 0 {
		b.WriteString("repository   -\n")
	}
	for _, f := range p.Folders {
		machines := slices.Sorted(maps.Keys(f.Paths))
		var paths []string
		for _, machine := range machines {
			paths = append(paths, machine+" "+f.Paths[machine])
		}
		where := strings.Join(paths, ", ")
		if where == "" {
			where = "no path yet"
		}
		fmt.Fprintf(&b, "folder       %s: %s, %s (%s)\n", f.Slug, f.Name, f.Access, where)
	}
	for _, r := range p.Roles {
		live := make([]string, 0, len(r.Sessions))
		for _, s := range r.Sessions {
			live = append(live, s.Handle)
		}
		sessions := strings.Join(live, ", ")
		if sessions == "" {
			sessions = "no live session"
		}
		choice := ""
		if r.CoordinatorChooses {
			choice = ", coordinator chooses provider/model"
		}
		if r.MachineChoice == "choose" {
			choice += ", coordinator chooses machine"
		}
		if r.Tier != "" {
			choice += ", tier " + r.Tier
		}
		fmt.Fprintf(&b, "role         %s: %s, %s, %s%s, model %s, effort %s (%s)\n", r.Address, r.Name, strings.ReplaceAll(r.Lifecycle, "_", " "), r.Provider, choice, orDash(r.Model), orDash(r.Effort), sessions)
	}
	for _, s := range p.Streams {
		scope := "paths only"
		switch s.ScopeKind {
		case protocol.StreamScopeTrackerProject:
			scope = "Linear project " + s.ScopeRef
		case protocol.StreamScopeLabel:
			scope = "label " + s.ScopeRef
		}
		extra := ""
		if len(s.Paths) > 0 {
			extra += ", paths " + strings.Join(s.Paths, " ")
		}
		if s.NotesPath != "" {
			extra += ", notes " + s.NotesPath + " in " + s.NotesRoot
		}
		if s.MaxWorkers != nil {
			extra += fmt.Sprintf(", at most %d workers", *s.MaxWorkers)
		}
		fmt.Fprintf(&b, "stream       %s: %s, %s%s, lead %s (%s)\n", s.Address, s.Name, scope, extra, s.Lead, s.Broadcast)
	}
	if p.TrackerKind != "" {
		fmt.Fprintf(&b, "tracker      %s %s\nmemory       %s %s\nmerging      %s\n", p.TrackerKind, orDash(p.TrackerRef), p.MemoryKind, orDash(p.MemoryRef), p.MergePolicy)
	} else {
		fmt.Fprintf(&b, "beads        %s\nengram       %s\nmerging      %s\n", orDash(p.BeadsDatabase), orDash(p.EngramProject), p.MergePolicy)
	}
	fmt.Fprintf(&b, "review       %s\n", orDash(p.ReviewPolicy))
	fmt.Fprintf(&b, "coordinator  %s %s, effort %s on %s %s\n", orDash(p.Coordinator.Provider), coordinatorModelText(p.Coordinator), orDash(p.Coordinator.Effort), p.Coordinator.Machine,
		p.Coordinator.Address)
	b.WriteString(tiersText(p.Tiers))
	rate := "no limit"
	if p.Limits.LaunchesPerHour > 0 {
		rate = fmt.Sprintf("%d", p.Limits.LaunchesPerHour)
	}
	fmt.Fprintf(&b, "workers      %d live of %d; %d launched in the last hour of %s; %d approvals pending\n",
		p.LiveWorkers, p.Limits.MaxWorkers, p.LaunchesLastHour, rate, p.PendingApprovals)
	fmt.Fprintf(&b, "machines     %s; subscription ceiling %d%%\n", strings.Join(p.Limits.Machines, ", "), p.Limits.SubscriptionCeilingPct)
	return b.String()
}

func orDash(s string) string {
	if s == "" {
		return "-"
	}
	return s
}

// switchCommand is `atc pause`, `atc resume`, `atc stop-workers` and `atc hands-off`: the owner's kill switches.
func switchCommand(name string, args []string, stdout, stderr io.Writer) int {
	if len(args) != 1 {
		return usageError(stderr, fmt.Errorf("%s takes one argument", name))
	}
	sw := protocol.LabSwitch{Project: args[0]}
	switch name {
	case "pause":
		sw.Switch = protocol.SwitchPause
	case "resume":
		sw.Switch = protocol.SwitchResume
	case "stop-workers":
		sw.Switch = protocol.SwitchStopWorkers
	default:
		on := args[0] == "on"
		if !on && args[0] != "off" {
			return usageError(stderr, fmt.Errorf("hands-off takes on or off"))
		}
		sw = protocol.LabSwitch{Switch: protocol.SwitchHandsOff, On: &on}
	}
	return withClient(stderr, func(ctx context.Context, client *localapi.Client) error {
		state, err := client.Switch(ctx, sw)
		if err != nil {
			return err
		}
		_, err = io.WriteString(stdout, switchesText(state))
		return err
	})
}

// switchesText renders the switches after a change.
func switchesText(s protocol.Switches) string {
	var b strings.Builder
	if s.HandsOff {
		b.WriteString("hands-off  on\n")
	} else {
		b.WriteString("hands-off  off\n")
	}
	for _, p := range s.Projects {
		state := "running"
		if p.Paused {
			state = "paused"
		}
		fmt.Fprintf(&b, "%-10s %s\n", p.Slug, state)
	}
	if len(s.StoppedLanes) > 0 {
		fmt.Fprintf(&b, "stopping   %d workers: lane:%s\n", len(s.StoppedLanes), strings.Join(s.StoppedLanes, ", lane:"))
	}
	return b.String()
}

// clock renders an epoch-millisecond time as the local clock.
func clock(ms int64) string {
	if ms == 0 {
		return "-"
	}
	return time.UnixMilli(ms).Format("15:04:05")
}

// coordinate runs one of the coordinator commands; args[0] names it.
func coordinate(args []string, in io.Reader, stdout, stderr io.Writer) int {
	if len(args) == 2 && (args[1] == "-h" || args[1] == "--help" || args[1] == "help") {
		_, _ = io.WriteString(stdout, coordinateUsage)
		return exitOK
	}
	switch args[0] {
	case "hosts":
		return hostsCommand(args[1:], stdout, stderr)
	case "launch":
		return launchCommand(args[1:], in, stdout, stderr)
	case "relaunch":
		return relaunchCommand(args[1:], in, stdout, stderr)
	case "stop":
		return stopCommand(args[1:], stdout, stderr)
	case "command":
		return commandCommand(args[1:], stdout, stderr)
	case "screen":
		return screenCommand(args[1:], stdout, stderr)
	case "answer":
		return answerCommand(args[1:], stdout, stderr)
	case "project":
		return projectCommand(args[1:], stdout, stderr)
	}
	return switchCommand(args[0], args[1:], stdout, stderr)
}

// tiersText is the project's tiers and order of work as atc project shows them (coordinators.md, "Tiers").
func tiersText(t protocol.ProjectTiers) string {
	var b strings.Builder
	for _, tier := range protocol.Tiers {
		var cells []string
		for _, provider := range []string{protocol.ProviderClaude, protocol.ProviderCodex} {
			e := t.Tiers[tier][provider]
			cells = append(cells, fmt.Sprintf("%s %s/%s", provider, orDefault(e.Model), orDefault(e.Effort)))
		}
		fmt.Fprintf(&b, "tier         %s: %s\n", tier, strings.Join(cells, ", "))
	}
	labels := make([]string, 0, len(t.RiskLabels))
	for _, label := range slices.Sorted(maps.Keys(t.RiskLabels)) {
		labels = append(labels, label+" "+t.RiskLabels[label])
	}
	order := "priority, then oldest"
	if t.BugsFirst {
		order = "bugs (" + strings.Join(t.BugLabels, ", ") + ") first, then priority, then oldest"
	}
	fmt.Fprintf(&b, "tiers        choice %s, default %s; risk labels %s\norder        %s\n", t.TierChoice, orDash(t.DefaultTier),
		orDash(strings.Join(labels, ", ")), order)
	if t.ReviewSizing {
		b.WriteString("reviews      sized to the work: at its tier, after green CI, a fix round on the fix's range\n")
	}
	return b.String()
}

func orDefault(s string) string { return cmp.Or(s, "default") }

// coordinatorModelText is the coordinator's model for atc project: a running coordinator whose model neither
// discovery nor its launch names ran the CLI's default, which is unknown here; one not started yet takes the CLI's
// default.
func coordinatorModelText(c protocol.ProjectCoordinator) string {
	switch {
	case c.Model != "":
		return c.Model
	case c.LaneID != "":
		return "unknown"
	default:
		return "(the CLI's default)"
	}
}
