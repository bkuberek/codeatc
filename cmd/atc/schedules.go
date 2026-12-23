package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"sort"
	"strings"
	"text/tabwriter"
	"time"
	_ "time/tzdata" // the zone of a schedule is a name the machine may not have a database for

	"github.com/bkuberek/codeatc/internal/localapi"
	"github.com/bkuberek/codeatc/internal/protocol"
)

// scheduleUsage is the usage of `atc schedule` (schedules.md, "Reading from a shell or an agent").
const scheduleUsage = `usage:
  atc schedule list [--json]                          the owner's schedules: timing, action, next run, last outcome
  atc schedule show [--json] [--runs N] <schedule>    one schedule (a name or an ID) and its newest runs
                                                      (20 by default, 1 to 100)

atc only reads schedules, and what a schedule sends or prompts shows as a size, not as text. Schedules are
created, changed, paused, run and deleted by the owner in the console's browser page (#/schedules).
`

// scheduleChangeRefusal is what `atc schedule` says to any command that would change a schedule: no route of a
// daemon does, so that an agent cannot leave work that runs as the owner on a timer (schedules.md, "Why browser
// only").
const scheduleChangeRefusal = "schedules change only in the console's browser page (#/schedules): atc lists and shows them, nothing more"

// scheduleCommand is `atc schedule list|show`.
func scheduleCommand(args []string, stdout, stderr io.Writer, now time.Time) int {
	if len(args) == 0 {
		_, _ = fmt.Fprintf(stderr, "atc: schedule takes list or show\n%s", scheduleUsage)
		return exitUsage
	}
	switch args[0] {
	case "-h", "--help", "help":
		_, _ = io.WriteString(stdout, scheduleUsage)
		return exitOK
	case "list", "ls":
		return scheduleList(args[1:], stdout, stderr, now)
	case "show":
		return scheduleShow(args[1:], stdout, stderr, now)
	}
	_, _ = fmt.Fprintf(stderr, "atc: schedule %s: %s\n%s", args[0], scheduleChangeRefusal, scheduleUsage)
	return exitUsage
}

func scheduleUsageError(stderr io.Writer, err error) int {
	_, _ = fmt.Fprintf(stderr, "atc: %v\n%s", err, scheduleUsage)
	return exitUsage
}

// scheduleList is `atc schedule list`.
func scheduleList(args []string, stdout, stderr io.Writer, now time.Time) int {
	flags := flag.NewFlagSet("atc schedule list", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	asJSON := flags.Bool("json", false, "print the schedules as JSON")
	if err := flags.Parse(args); err != nil || flags.NArg() > 0 {
		return scheduleUsageError(stderr, errors.New("schedule list takes only --json"))
	}
	return withClient(stderr, func(ctx context.Context, client *localapi.Client) error {
		list, err := client.Schedules(ctx)
		if err != nil {
			return scheduleRefusal(err)
		}
		if *asJSON {
			printJSON(stdout, list)
			return nil
		}
		_, err = io.WriteString(stdout, schedulesText(list, now))
		return err
	})
}

// scheduleShow is `atc schedule show`.
func scheduleShow(args []string, stdout, stderr io.Writer, now time.Time) int {
	flags := flag.NewFlagSet("atc schedule show", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	asJSON := flags.Bool("json", false, "print the schedule and its runs as JSON")
	runs := flags.Int("runs", 0, "how many of the newest runs to show, 1 to 100 (20 by default)")
	words, err := parseInterspersed(flags, args)
	if err != nil || len(words) != 1 {
		return scheduleUsageError(stderr, errors.New("schedule show takes one schedule, a name or an ID, with --json and --runs N"))
	}
	given := false
	flags.Visit(func(f *flag.Flag) { given = given || f.Name == "runs" })
	if given && (*runs < 1 || *runs > protocol.MaxScheduleRuns) {
		return scheduleUsageError(stderr, fmt.Errorf("--runs is a number from 1 to %d", protocol.MaxScheduleRuns))
	}
	return withClient(stderr, func(ctx context.Context, client *localapi.Client) error {
		detail, err := client.Schedule(ctx, words[0], *runs)
		if err != nil {
			return scheduleRefusal(err)
		}
		if *asJSON {
			printJSON(stdout, detail)
			return nil
		}
		_, err = io.WriteString(stdout, scheduleDetailText(detail, now))
		return err
	})
}

// scheduleRefusal says to upgrade an atcd that has no schedule routes: one older than release A3 answers the
// router's plain 404, which is no error body of atcd's.
func scheduleRefusal(err error) error {
	var refused *protocol.Error
	if errors.As(err, &refused) && refused.Status == http.StatusNotFound && refused.Detail.Code == protocol.CodeInternal {
		return errors.New("this machine's atcd is older than schedules: upgrade atcd and restart it")
	}
	return err
}

// zoneOf is the location a schedule's times are shown in: its own zone, then the list's, then UTC.
func zoneOf(zones ...string) *time.Location {
	for _, name := range zones {
		if name == "" {
			continue
		}
		if loc, err := time.LoadLocation(name); err == nil {
			return loc
		}
	}
	return time.UTC
}

// zoned is an instant in epoch milliseconds as the zone writes it.
func zoned(ms int64, loc *time.Location) string {
	return time.UnixMilli(ms).In(loc).Format("2006-01-02 15:04 MST")
}

func stringOf(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}

// timingText is a schedule's timing in words, then its expression, or its instant, in the zone.
func timingText(s protocol.Schedule, loc *time.Location) string {
	text := s.TimingText
	switch {
	case s.Cron != nil:
		return strings.TrimSpace(text + " (" + *s.Cron + ")")
	case s.At != nil:
		return strings.TrimSpace(text + " (" + zoned(*s.At, loc) + ")")
	}
	return text
}

// actionString reads a string field of an action, and "" when it is absent or of another type.
func actionString(action map[string]any, key string) string {
	text, _ := action[key].(string)
	return text
}

// firstOf is the first of the texts that is not empty.
func firstOf(texts ...string) string {
	for _, text := range texts {
		if text != "" {
			return text
		}
	}
	return ""
}

// actionLine is an action in one line: `send → handle:codeatc-worker-3`, `launch codex on beta in codeatc`, `start
// the codeatc coordinator`, `resume codeatc-worker-12`.
func actionLine(action map[string]any) string {
	switch kind := actionString(action, "kind"); kind {
	case protocol.ScheduleSend:
		to := actionString(action, "to")
		if handle := actionString(action, "to_handle"); handle != "" {
			to = handle
			if !strings.Contains(handle, ":") {
				to = protocol.AddressHandle + handle
			}
		}
		return "send → " + to
	case protocol.ScheduleLaunch:
		return fmt.Sprintf("launch %s on %s in %s", actionString(action, "provider"),
			firstOf(actionString(action, "machine_name"), actionString(action, "machine")),
			firstOf(actionString(action, "project_slug"), actionString(action, "project")))
	case protocol.ScheduleCoordinator:
		return fmt.Sprintf("start the %s coordinator", firstOf(actionString(action, "project_slug"), actionString(action, "project")))
	case protocol.ScheduleResume:
		return "resume " + firstOf(actionString(action, "handle"), protocol.AddressLane+actionString(action, "lane_id"))
	default:
		return kind
	}
}

// nextText is the next run in the zone, or "paused".
func nextText(s protocol.Schedule, loc *time.Location) string {
	switch {
	case s.Paused:
		return "paused"
	case s.NextRunAt == nil:
		return "none"
	}
	return zoned(*s.NextRunAt, loc)
}

// lastText is the last outcome with its reason, and when it was.
func lastText(s protocol.Schedule, loc *time.Location) string {
	if s.LastOutcome == nil {
		return "never ran"
	}
	out := *s.LastOutcome
	if s.LastReason != nil && *s.LastReason != "" {
		out += " (" + *s.LastReason + ")"
	}
	if s.LastRunAt == nil {
		return out
	}
	return out + " " + zoned(*s.LastRunAt, loc)
}

// schedulesText renders the list as a table.
func schedulesText(list protocol.ScheduleList, _ time.Time) string {
	var b strings.Builder
	if len(list.Schedules) == 0 {
		b.WriteString("no schedules\n")
		return b.String()
	}
	if list.TimeZone != "" {
		fmt.Fprintf(&b, "times in %s\n", list.TimeZone)
	}
	table := tabwriter.NewWriter(&b, 0, 4, 2, ' ', 0)
	_, _ = fmt.Fprintln(table, "NAME\tTIMING\tACTION\tNEXT\tLAST")
	for _, s := range list.Schedules {
		loc := zoneOf(s.TimeZone, list.TimeZone)
		_, _ = fmt.Fprintf(table, "%s\t%s\t%s\t%s\t%s\n", s.Name, timingText(s, loc), actionLine(s.Action), nextText(s, loc), lastText(s, loc))
	}
	_ = table.Flush()
	return b.String()
}

// actionFields are the fields of an action, one to a line and in the order the spec gives them first, then the
// rest by name. A body or a prompt that reached here is shown as its size, never as text.
func actionFields(action map[string]any) []string {
	order := []string{"kind", "to", "to_handle", "machine_name", "machine", "project_slug", "project", "provider", "repository", "lane", "lane_id", "handle"}
	seen := map[string]bool{}
	var keys []string
	for _, k := range order {
		if _, ok := action[k]; ok {
			keys, seen[k] = append(keys, k), true
		}
	}
	var rest []string
	for k := range action {
		if !seen[k] {
			rest = append(rest, k)
		}
	}
	sort.Strings(rest)
	var lines []string
	for _, k := range append(keys, rest...) {
		switch k {
		case "body", "prompt":
			if text, ok := action[k].(string); ok {
				lines = append(lines, fmt.Sprintf("%s_bytes: %d", k, len(text)))
			}
			continue
		}
		lines = append(lines, fmt.Sprintf("%s: %v", k, action[k]))
	}
	return lines
}

// scheduleDetailText renders one schedule and its runs.
func scheduleDetailText(d protocol.ScheduleDetail, _ time.Time) string {
	s := d.Schedule
	loc := zoneOf(s.TimeZone)
	var b strings.Builder
	fmt.Fprintf(&b, "%s  (%s)\n", s.Name, s.ID)
	fmt.Fprintf(&b, "timing    %s\n", timingText(s, loc))
	fmt.Fprintf(&b, "zone      %s\n", firstOf(s.TimeZone, "UTC"))
	fmt.Fprintf(&b, "action    %s\n", actionLine(s.Action))
	for _, line := range actionFields(s.Action) {
		fmt.Fprintf(&b, "          %s\n", line)
	}
	fmt.Fprintf(&b, "next run  %s\n", nextText(s, loc))
	fmt.Fprintf(&b, "last run  %s\n", lastText(s, loc))
	fmt.Fprintf(&b, "created   %s, updated %s\n", zoned(s.CreatedAt, loc), zoned(s.UpdatedAt, loc))
	if len(d.Runs) == 0 {
		b.WriteString("\nno runs yet\n")
		return b.String()
	}
	fmt.Fprintf(&b, "\nthe newest %d run(s):\n", len(d.Runs))
	for _, r := range d.Runs {
		fmt.Fprintf(&b, "slot %s  %s  fired %s  %s", zoned(r.DueAt, loc), r.Trigger, zoned(r.FiredAt, loc), r.Outcome)
		if reason := stringOf(r.Reason); reason != "" {
			b.WriteString(": " + reason)
		}
		b.WriteByte('\n')
		if detail := stringOf(r.Detail); detail != "" {
			fmt.Fprintf(&b, "    detail   %s\n", detail)
		}
		if lane := stringOf(r.LaneID); lane != "" {
			fmt.Fprintf(&b, "    lane     %s\n", lane)
		}
		if launch := stringOf(r.LaunchID); launch != "" {
			fmt.Fprintf(&b, "    launch   %s\n", launch)
		}
		if len(r.MessageIDs) > 0 {
			fmt.Fprintf(&b, "    messages %s\n", strings.Join(r.MessageIDs, ", "))
		}
	}
	return b.String()
}
