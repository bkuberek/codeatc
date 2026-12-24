package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"strings"

	"github.com/bkuberek/codeatc/internal/localapi"
	"github.com/bkuberek/codeatc/internal/mcpserver"
	"github.com/bkuberek/codeatc/internal/protocol"
)

func queueCommand(args []string, stdout, stderr io.Writer) int {
	flags := flag.NewFlagSet("atc "+args[0], flag.ContinueOnError)
	flags.SetOutput(stderr)
	var req protocol.LabQueue
	flags.StringVar(&req.Project, "project", "", "filter by project")
	asJSON := flags.Bool("json", false, "print JSON")
	if err := flags.Parse(args[1:]); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return exitOK
		}
		return exitUsage
	}
	if args[0] == "unqueue" {
		if flags.NArg() != 1 {
			return usageError(stderr, fmt.Errorf("atc unqueue takes a queue ID"))
		}
		req.ID = flags.Arg(0)
		if !protocol.ValidULID(req.ID) {
			return usageError(stderr, fmt.Errorf("id is a queue ULID"))
		}
	} else if flags.NArg() != 0 {
		return usageError(stderr, fmt.Errorf("atc queue takes only --project and --json"))
	}
	return withClient(stderr, func(ctx context.Context, client *localapi.Client) error {
		reply, err := client.Queue(ctx, req)
		if err != nil {
			return err
		}
		if *asJSON {
			printJSON(stdout, reply)
		} else {
			_, _ = io.WriteString(stdout, queueText(reply))
		}
		return nil
	})
}

func queueText(reply protocol.QueueReply) string {
	if reply.ID != "" {
		if reply.Canceled {
			return "canceled queued launch " + reply.ID + "\n"
		}
		return "launch " + reply.ID + " is no longer queued\n"
	}
	if len(reply.Entries) == 0 {
		return "No queued launches.\n"
	}
	var out strings.Builder
	for _, entry := range reply.Entries {
		fmt.Fprintf(&out, "%s  %s on %s (requested by %s, expires %s)", entry.ID, entry.Label, entry.Machine, entry.RequestedBy, clock(entry.ExpiresAt))
		for _, reason := range entry.LastReasons {
			fmt.Fprintf(&out, "; %s", reason.Message)
		}
		out.WriteByte('\n')
	}
	return out.String()
}

func addQueueTools(server *mcpserver.Server, client *localapi.Client) {
	server.Add(mcpserver.Tool{Name: "atc_queue", Description: "List queued launches in your project, including expiry and blocking reasons.",
		InputSchema: json.RawMessage(`{"type":"object","properties":{}}`),
		Handler: func(ctx context.Context, _ json.RawMessage) mcpserver.Result {
			reply, err := client.Queue(ctx, protocol.LabQueue{})
			if err != nil {
				return failure(err.Error())
			}
			return mcpserver.Result{Text: queueText(reply)}
		}})
	server.Add(mcpserver.Tool{Name: "atc_unqueue", Description: "Cancel a queued launch in your project by queue ID.",
		InputSchema: json.RawMessage(`{"type":"object","properties":{"id":{"type":"string"}},"required":["id"]}`),
		Handler: func(ctx context.Context, args json.RawMessage) mcpserver.Result {
			var in protocol.LabQueue
			if err := json.Unmarshal(args, &in); err != nil {
				return failure(err.Error())
			}
			if !protocol.ValidULID(in.ID) {
				return failure("id is a queue ULID")
			}
			reply, err := client.Queue(ctx, in)
			if err != nil {
				return failure(err.Error())
			}
			return mcpserver.Result{Text: queueText(reply)}
		}})
}
