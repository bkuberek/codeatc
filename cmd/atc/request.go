package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/bkuberek/codeatc/internal/localapi"
	"github.com/bkuberek/codeatc/internal/mcpserver"
	"github.com/bkuberek/codeatc/internal/protocol"
)

const requestUsage = `usage: atc request answer [--json] [--comment <text>] <request-id> <option>...
       atc request escalate [--json] [--note <text>] <request-id>
       atc request cancel [--json] <request-id>

For the coordinator a request went to: answer it with one of its options, or pass it to the owner. For the asker: cancel
its own open request. The owner answers requests on the console's Approvals page, and at a shell is refused here.
The request's ID is in the first line of its message: [request <request-id> ...].
`

// request is `atc request`: the answer, the escalation and the cancel of an owner request. atcd forwards each as the
// session at the other end of the socket, and the console says who may.
func request(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		return requestUsageError(stderr, errors.New("name an action: answer, escalate or cancel"))
	}
	if args[0] == "-h" || args[0] == "--help" || args[0] == "help" {
		_, _ = io.WriteString(stdout, requestUsage)
		return exitOK
	}
	name, rest := args[0], args[1:]
	flags := flag.NewFlagSet("atc request "+name, flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	asJSON := flags.Bool("json", false, "print the answer as JSON")
	var comment, note *string
	switch name {
	case "answer":
		comment = flags.String("comment", "", "plain text for the asker")
	case "escalate":
		note = flags.String("note", "", "plain text for the owner")
	case "cancel":
	default:
		return requestUsageError(stderr, fmt.Errorf("unknown action %q: answer, escalate or cancel", name))
	}
	words, err := parseInterspersed(flags, rest)
	if err != nil {
		return requestUsageError(stderr, err)
	}
	if len(words) == 0 || !protocol.ValidULID(words[0]) {
		return requestUsageError(stderr, errors.New("name the request by its ID, a ULID"))
	}
	id, words := words[0], words[1:]
	if name != "answer" && len(words) > 0 {
		return requestUsageError(stderr, fmt.Errorf("%s takes only the request's ID", name))
	}
	var call func(ctx context.Context, client *localapi.Client) (protocol.RequestActionReply, error)
	switch name {
	case "answer":
		body := protocol.RequestAnswerBody{Option: strings.Join(words, " "), Comment: *comment}
		if err := body.Check(); err != nil {
			return requestUsageError(stderr, err)
		}
		call = func(ctx context.Context, c *localapi.Client) (protocol.RequestActionReply, error) {
			return c.AnswerRequest(ctx, id, body)
		}
	case "escalate":
		body := protocol.RequestEscalateBody{Note: *note}
		if err := protocol.CheckNote(body.Note); err != nil {
			return requestUsageError(stderr, err)
		}
		call = func(ctx context.Context, c *localapi.Client) (protocol.RequestActionReply, error) {
			return c.EscalateRequest(ctx, id, body)
		}
	default:
		call = func(ctx context.Context, c *localapi.Client) (protocol.RequestActionReply, error) {
			return c.CancelRequest(ctx, id)
		}
	}
	client, err := localapi.NewDefaultClient()
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "atc: %v\n", err)
		return exitFailure
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	reply, err := call(ctx, client)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "atc: %s\n", describeRequestError(client, err))
		return exitFailure
	}
	if *asJSON {
		printJSON(stdout, reply)
		return exitOK
	}
	_, _ = io.WriteString(stdout, mcpserver.ActionText(reply))
	return exitOK
}

func requestUsageError(stderr io.Writer, err error) int {
	_, _ = fmt.Fprintf(stderr, "atc: %v\n%s", err, requestUsage)
	return exitUsage
}
