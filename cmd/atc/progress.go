package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/bkuberek/codeatc/internal/localapi"
	"github.com/bkuberek/codeatc/internal/mcpserver"
	"github.com/bkuberek/codeatc/internal/protocol"
)

const progressUsage = `usage: atc progress [--json] [--item <id>] [--state in_progress|in_review|blocked|done] [<note>...]

Says which item you work on and how it goes, for the owner's Work view (work.md). --item names the item in the
project's tracker's form (a Beads issue, a task file's ID, or a short name of your task with no tracker); give it when
you start and when you move to another item. --state is how it goes. The note is one line of at most 200 bytes; leave it
out to clear the last one. It changes the console's view of your own session only, never the tracker: update the item
with the tracker's own tools. A call that repeats what you said changes nothing; at most 60 calls an hour.
`

// progress is `atc progress`.
func progress(args []string, stdout, stderr io.Writer) int {
	if len(args) == 1 && (args[0] == "-h" || args[0] == "--help" || args[0] == "help") {
		_, _ = io.WriteString(stdout, progressUsage)
		return exitOK
	}
	flags := flag.NewFlagSet("atc progress", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	item := flags.String("item", "", "the item you work on")
	state := flags.String("state", "", "in_progress, in_review, blocked or done")
	asJSON := flags.Bool("json", false, "print the answer as JSON")
	words, err := parseInterspersed(flags, args)
	if err != nil {
		return progressUsageError(stderr, err)
	}
	body := protocol.ProgressBody{Item: *item, State: *state, Note: strings.Join(words, " ")}
	if err := body.Check(); err != nil {
		return progressUsageError(stderr, err)
	}
	client, err := localapi.NewDefaultClient()
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "atc: %v\n", err)
		return exitFailure
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	reply, err := client.Progress(ctx, body)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "atc: %s\n", describeProgressError(client, err))
		return exitFailure
	}
	if *asJSON {
		printJSON(stdout, reply)
		return exitOK
	}
	_, _ = io.WriteString(stdout, mcpserver.ProgressText(reply))
	return exitOK
}

func progressUsageError(stderr io.Writer, err error) int {
	_, _ = fmt.Fprintf(stderr, "atc: %v\n%s", err, progressUsage)
	return exitUsage
}

// describeProgressError names an atcd from before release A5, whose socket has no atc_progress route.
func describeProgressError(client *localapi.Client, err error) string {
	var refused *protocol.Error
	if errors.As(err, &refused) && refused.Status == http.StatusNotFound && refused.Detail.Code == protocol.CodeInternal {
		return "this machine's atcd is older than atc progress: upgrade atcd and restart it"
	}
	return describeError(client, err)
}
