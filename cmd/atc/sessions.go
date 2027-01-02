package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/bkuberek/codeatc/internal/localapi"
	"github.com/bkuberek/codeatc/internal/protocol"
)

// sessions is `atc sessions`: the live sessions with their handles and the addresses that reach them, which is what
// `atc send` takes. A handle is also what `atc stop`, `atc command`, `atc screen` and `atc answer` take.
func sessions(args []string, stdout, stderr io.Writer) int {
	flags := flag.NewFlagSet("atc sessions", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	asJSON := flags.Bool("json", false, "print the directory as JSON")
	if err := flags.Parse(args); err != nil || flags.NArg() > 0 {
		_, _ = fmt.Fprintf(stderr, "atc: sessions takes only --json\n%s", usage)
		return exitUsage
	}
	client, err := localapi.NewDefaultClient()
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "atc: %v\n", err)
		return exitFailure
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	directory, err := client.Sessions(ctx)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "atc: %s\n", describeError(client, err))
		return exitFailure
	}
	if *asJSON {
		encoder := json.NewEncoder(stdout)
		encoder.SetIndent("", "  ")
		_ = encoder.Encode(directory)
		return exitOK
	}
	_, _ = io.WriteString(stdout, directoryText(directory))
	return exitOK
}

// directoryText renders the directory for a person: one row for each session, with its handle and its best address, and the
// projects and the owner below.
func directoryText(d protocol.Directory) string {
	var b strings.Builder
	table := tabwriter.NewWriter(&b, 0, 4, 2, ' ', 0)
	_, _ = fmt.Fprintln(table, "HANDLE\tADDRESS\tPROVIDER\tMACHINE\tPROJECT\tROLE\tTIER\tSTATE\tRECEIVES")
	for _, s := range d.Sessions {
		address := s.LaneID
		if len(s.Addresses) > 0 {
			address = s.Addresses[0]
		}
		if s.Self {
			address += " (you)"
		}
		state := s.State
		if s.StateReason != "" {
			state += " (" + s.StateReason + ")"
		}
		receives := "no"
		if s.CanReceive {
			receives = "yes"
		}
		_, _ = fmt.Fprintf(table, "%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\n", dash(s.Handle), address, s.Provider, s.Machine, dash(s.Project), s.Role, tierCell(s), state, receives)
	}
	_ = table.Flush()
	if len(d.Projects) > 0 {
		b.WriteString("\n")
		for _, p := range d.Projects {
			fmt.Fprintf(&b, "%s (%d live)", p.Broadcast, p.Live)
			if p.Coordinator != "" {
				fmt.Fprintf(&b, ", %s", p.Coordinator)
			}
			if p.Paused {
				b.WriteString(", paused")
			}
			b.WriteString("\n")
			for _, s := range p.Streams {
				fmt.Fprintf(&b, "  %s (%d live)", s.Broadcast, s.Live)
				if s.Coordinator != "" {
					fmt.Fprintf(&b, ", %s", s.Coordinator)
				}
				b.WriteString("\n")
			}
		}
	}
	fmt.Fprintf(&b, "\n%s reaches the owner. `atc sessions --json` lists every address of every session.\n", d.Owner)
	return b.String()
}

func dash(s string) string {
	if s == "" {
		return "-"
	}
	return s
}

// tierCell is a session's TIER: its tier, and for an escalation the attempt it escalated (coordinators.md,
// "Escalation").
func tierCell(s protocol.DirectorySession) string {
	if s.EscalatedFrom == "" {
		return dash(s.Tier)
	}
	return dash(s.Tier) + ", escalated from " + s.EscalatedFrom
}
