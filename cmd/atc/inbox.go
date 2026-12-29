package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/bkuberek/codeatc/internal/localapi"
)

// hookTimeout bounds what `atc inbox --codex-hook` waits for atcd. Codex runs the hook after every tool call and
// waits for it, so an atcd that is slow to answer costs the turn this long at most.
const hookTimeout = 2 * time.Second

// maxHookInput is how much of the hook's input is read and thrown away: Codex writes the tool call's JSON on
// standard input, and the hook needs none of it.
const maxHookInput = 4 << 20

// inbox is `atc inbox`: the messages that atcd holds for the session the command runs in and that no turn of it
// has taken yet (messaging.md, "Waiting messages"). --count prints their number, --json the list, and
// --codex-hook is the PostToolUse hook that atcd gives the Codex sessions it launches (terminal.md, "Launch
// command"): it prints a notice for Codex to add to the turn when a message that no notice named waits, and
// nothing otherwise.
func inbox(args []string, in io.Reader, stdout, stderr io.Writer) int {
	flags := flag.NewFlagSet("atc inbox", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	count := flags.Bool("count", false, "print the number of waiting messages")
	asJSON := flags.Bool("json", false, "print the waiting messages as JSON")
	hook := flags.Bool("codex-hook", false, "run as Codex's PostToolUse hook")
	if err := flags.Parse(args); err != nil || flags.NArg() > 0 || btoi(*count)+btoi(*asJSON)+btoi(*hook) > 1 {
		_, _ = fmt.Fprintf(stderr, "atc: inbox takes one of --count, --json or --codex-hook\n%s", usage)
		return exitUsage
	}
	if *hook {
		codexHook(in, stdout)
		return exitOK
	}
	client, err := localapi.NewDefaultClient()
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "atc: %v\n", err)
		return exitFailure
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	waiting, err := client.Waiting(ctx, false)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "atc: %s\n", describeError(client, err))
		return exitFailure
	}
	switch {
	case *count:
		_, _ = fmt.Fprintln(stdout, len(waiting.Messages))
	case *asJSON:
		encoder := json.NewEncoder(stdout)
		encoder.SetIndent("", "  ")
		_ = encoder.Encode(waiting)
	default:
		_, _ = io.WriteString(stdout, waitingText(waiting.Messages))
	}
	return exitOK
}

func btoi(b bool) int {
	if b {
		return 1
	}
	return 0
}

// waitingText renders the waiting messages for a person.
func waitingText(messages []localapi.WaitingMessage) string {
	if len(messages) == 0 {
		return "No message waits for this session.\n"
	}
	var b strings.Builder
	for _, m := range messages {
		b.WriteString(messageLine(m))
		if m.HandedOff {
			b.WriteString(" (handed off: it arrives when the current turn ends)")
		}
		b.WriteByte('\n')
		if m.Body != "" {
			b.WriteString(m.Body)
			b.WriteByte('\n')
		}
	}
	return b.String()
}

// messageLine names one waiting message: its ID, its sender and its kind, as far as atcd knows them.
func messageLine(m localapi.WaitingMessage) string {
	line := m.ID
	if m.From != "" {
		line += " from " + m.From
	}
	if m.Kind != "" {
		line += " · kind " + m.Kind
	}
	return line
}

// codexHook is `atc inbox --codex-hook`. It never fails the tool call: an atcd that is not there, slow, or refusing
// means no notice, and the exit status is always 0. The notice goes to the model as additional context of the
// PostToolUse event, the one output of that event that Codex shows the model.
func codexHook(in io.Reader, stdout io.Writer) {
	if in != nil {
		_, _ = io.Copy(io.Discard, io.LimitReader(in, maxHookInput))
	}
	client, err := localapi.NewDefaultClient()
	if err != nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), hookTimeout)
	defer cancel()
	waiting, err := client.Waiting(ctx, true)
	if err != nil || len(waiting.Messages) == 0 {
		return
	}
	output := map[string]any{"hookSpecificOutput": map[string]string{
		"hookEventName": "PostToolUse", "additionalContext": noticeText(waiting.Messages),
	}}
	_ = json.NewEncoder(stdout).Encode(output)
}

// noticeText is what a busy Codex session reads after a tool call when messages wait for it.
func noticeText(messages []localapi.WaitingMessage) string {
	var b strings.Builder
	if len(messages) == 1 {
		b.WriteString("[atc] An atc message waits for this session: ")
	} else {
		fmt.Fprintf(&b, "[atc] %d atc messages wait for this session: ", len(messages))
	}
	for i, m := range messages {
		if i > 0 {
			b.WriteString("; ")
		}
		b.WriteString(messageLine(m))
	}
	b.WriteString(". Codex delivers atc messages only when the current turn ends. Read the body now with atc inbox; reading does not change delivery state.")
	return b.String()
}
