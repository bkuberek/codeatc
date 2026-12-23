package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/bkuberek/codeatc/internal/localapi"
	"github.com/bkuberek/codeatc/internal/mcpserver"
	"github.com/bkuberek/codeatc/internal/protocol"
)

// relaunchUsage is the usage of `atc relaunch`, a coordinator's relaunch of a worker it launched.
const relaunchUsage = `usage:
  atc relaunch [--json] [--resume] [--launch-id <id>] <session> [<prompt>... | -]
                                                              start the next generation of an ended worker you
                                                              launched, on its machine and with its launch options;
                                                              --resume continues its conversation. The prompt is the
                                                              opening prompt: without one, a resume sends none and a
                                                              plain relaunch repeats the last task. The owner
                                                              relaunches from the session's page instead
`

// stringsFlag is a flag that may be given more than once.
type stringsFlag []string

func (f *stringsFlag) String() string     { return strings.Join(*f, ",") }
func (f *stringsFlag) Set(v string) error { *f = append(*f, v); return nil }

// launchOptionFlags adds --add-dir and --codex-config to a launch's flags, and returns how to read them into the
// typed options: atc builds the typed object and never passes text through to the CLI.
func launchOptionFlags(flags *flag.FlagSet) func() (protocol.LaunchOptions, error) {
	var dirs, config stringsFlag
	flags.Var(&dirs, "add-dir", "an extra directory for the CLI, an absolute path on the machine (repeatable)")
	flags.Var(&config, "codex-config", "an allowlisted Codex setting as <key>=<value>, a list comma-separated (repeatable)")
	return func() (protocol.LaunchOptions, error) {
		codexConfig, err := protocol.ParseCodexConfigFlags(config)
		if err != nil {
			return protocol.LaunchOptions{}, err
		}
		return protocol.LaunchOptions{AddDirs: dirs, CodexConfig: codexConfig}, nil
	}
}

// relaunchCommand is `atc relaunch`.
func relaunchCommand(args []string, in io.Reader, stdout, stderr io.Writer) int {
	if len(args) == 1 && (args[0] == "-h" || args[0] == "--help" || args[0] == "help") {
		_, _ = io.WriteString(stdout, relaunchUsage)
		return exitOK
	}
	flags := flag.NewFlagSet("atc relaunch", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	asJSON := flags.Bool("json", false, "print the answer as JSON")
	resume := flags.Bool("resume", false, "continue the worker's conversation")
	launchID := flags.String("launch-id", "", "a ULID that makes the request idempotent")
	words, err := parseInterspersed(flags, args)
	if err != nil || len(words) == 0 {
		return relaunchUsageError(stderr, errors.New("relaunch takes one session: its handle or its lane ID, then an optional prompt"))
	}
	req := protocol.LabRelaunch{LaneID: laneArg(words[0]), Resume: *resume, LaunchID: *launchID}
	if len(words) > 1 {
		prompt, err := bodyOf(words[1:], in)
		if err != nil {
			return relaunchUsageError(stderr, err)
		}
		req.Prompt = &prompt
	}
	if req.LaunchID == "" {
		req.LaunchID = protocol.NewULID()
	}
	if err := req.Validate(); err != nil {
		return relaunchUsageError(stderr, err)
	}
	return withClient(stderr, func(ctx context.Context, client *localapi.Client) error {
		reply, err := client.Relaunch(ctx, req)
		if err != nil {
			return relaunchRefusal(err)
		}
		if *asJSON {
			printJSON(stdout, reply)
			return nil
		}
		_, err = io.WriteString(stdout, relaunchText(reply))
		return err
	})
}

func relaunchUsageError(stderr io.Writer, err error) int {
	_, _ = fmt.Fprintf(stderr, "atc: %v\n%s", err, relaunchUsage)
	return exitUsage
}

// relaunchRefusal says to upgrade an atcd that has no relaunch route: one older than release A2 answers 404.
func relaunchRefusal(err error) error {
	var refused *protocol.Error
	if errors.As(err, &refused) && refused.Status == http.StatusNotFound && refused.Detail.Code == protocol.CodeInternal {
		return errors.New("atcd on this machine is older than atc relaunch: upgrade atcd")
	}
	return err
}

// relaunchText says what a relaunch made: the lane's next generation, or the approval it waits on.
func relaunchText(r protocol.LabLaunchReply) string {
	if r.Status == protocol.LabAwaitingApproval {
		return fmt.Sprintf("awaiting the owner's approval %s to relaunch %s (launch %s); it expires at %s. "+
			"The console tells you when the owner decides.\n", r.ApprovalID, r.Handle, r.LaunchID, clock(r.ExpiresAt))
	}
	repeat := ""
	if !r.Created {
		repeat = " (the console had this relaunch already)"
	}
	return fmt.Sprintf("relaunched %s (lane:%s) as generation %d, state %s%s\n", r.Handle, r.LaneID, r.Generation, r.State, repeat)
}

// relaunchSchema is atc_relaunch's arguments.
const relaunchSchema = `{"type":"object","properties":{
"lane_id":{"type":"string","description":"The ended worker to relaunch: its handle (such as codeatc-worker-3) or its lane ID, from your atc_launch answer. Only a worker you launched."},
"resume":{"type":"boolean","description":"Continue the worker's conversation (its last generation's provider session) instead of starting it afresh."},
"prompt":{"type":"string","description":"The opening prompt. Without one, a resume sends none (the conversation holds the task) and a fresh relaunch repeats the worker's last task."},
"expires_in_ms":{"type":"integer","minimum":1,"description":"How long the launch may wait for its machine; 10 minutes by default."}},
"required":["lane_id"]}`

// addRelaunchTool registers atc_relaunch.
func addRelaunchTool(server *mcpserver.Server, client *localapi.Client) {
	server.Add(mcpserver.Tool{
		Name: "atc_relaunch",
		Description: "Relaunch an ended worker you launched as its next generation, on its machine, with its repository, branch, model, " +
			"permission mode and launch options, resuming its conversation (resume:true) or starting afresh. The console checks " +
			"the project's autonomy level, kill switches and limits as for atc_launch; under the supervised level it waits for the owner. " +
			"To give a worker other launch options, launch a new one.",
		InputSchema: json.RawMessage(relaunchSchema),
		Handler: func(ctx context.Context, args json.RawMessage) mcpserver.Result {
			return labRelaunch(ctx, client, args)
		},
	})
}

func labRelaunch(ctx context.Context, client *localapi.Client, args json.RawMessage) mcpserver.Result {
	var in protocol.LabRelaunch
	if err := decodeArgs(args, &in); err != nil {
		return failure("the arguments are lane_id and prompt (strings), resume (a boolean) and expires_in_ms (an integer)")
	}
	in.LaneID, in.LaunchID = laneArg(in.LaneID), protocol.NewULID()
	if err := in.Validate(); err != nil {
		return failure(err.Error())
	}
	reply, err := client.Relaunch(ctx, in)
	if err != nil {
		return failure(describeError(client, relaunchRefusal(err)))
	}
	return mcpserver.Result{Text: strings.TrimRight(relaunchText(reply), "\n")}
}
