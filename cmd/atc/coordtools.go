package main

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/bkuberek/codeatc/internal/localapi"
	"github.com/bkuberek/codeatc/internal/mcpserver"
	"github.com/bkuberek/codeatc/internal/protocol"
)

// The arguments of the coordinator tools (coordinators.md, "Tools").
const (
	hostsSchema  = `{"type":"object","properties":{}}`
	launchSchema = `{"type":"object","properties":{
"queue":{"type":"boolean","description":"Wait for temporary capacity or limits to clear instead of retrying in a loop."},
"ttl":{"type":"string","description":"With queue: maximum wait, default 30m, from 1m to 24h."},
"machine":{"type":"string","description":"The machine to launch on, by name, or auto. Use auto (or omit it) unless the task needs a particular machine: the console places a worker on the allowed machine with the fewest workers against its cap, then the most free memory, and its answer says where and why. atc_hosts shows capacity, provider sign-in, subscription windows and fair shares. For a role, omitting it keeps the role's machine, or with Coordinator chooses selects an eligible machine by free cap then subscription headroom."},
"provider":{"type":"string","enum":["claude","codex"],"description":"The worker's CLI."},
"repository":{"type":"string","description":"The project's repository to work in, by slug (atc_project lists them); the home repository when absent."},
"issue_ref":{"type":"string","description":"The issue the worker takes in the project tracker."},
"beads_issue":{"type":"string","description":"Old name for issue_ref."},
"branch":{"type":"string","description":"The worktree's branch: <issue-id>-<slug>."},
"name":{"type":"string","description":"The session's name: Claude Code shows it and Remote Control uses it. Default <project>-worker-<issue or lane>."},
"prompt":{"type":"string","description":"The opening prompt: the task, the acceptance checks, and how to report (send answer to coordinator:<project>)."},
"model":{"type":"string","description":"The model, when not the CLI's default."},
"permission_mode":{"type":"string","description":"Provider permissions: Claude default (CLI settings), acceptEdits (allow edits), auto (review permissions), manual (ask), dontAsk (deny prompts), plan (inspect only), bypassPermissions (skip checks). Codex default (CLI settings), full_auto (workspace-write:never), bypass (no sandbox or approvals), approve_for_me (automatic review; cannot narrow to read-only), or <sandbox>:<approval>, with sandbox read-only/workspace-write/danger-full-access and approval on-request/never. Project default when absent. A coordinator may name only the project's mode or a narrower one; a wider one is refused."},
"effort":{"type":"string","description":"Provider reasoning effort; empty uses the CLI default."},
"tier":{"type":"string","enum":["light","standard","deep"],"description":"The tier the task's risk calls for (the brief's rubric): light for specified, local, checkable work; standard for a specified feature or fix; deep for design, missing specs, cross-cutting, concurrency, security or migrations. It sets the model and effort from the project's tiers (atc_project shows them); a model or effort you also name wins. Absent: a worker runs at the project's default tier and a role at its own; with review_sizing on, the reviewer role launched with for_lane runs at the tier of the work it reviews, unless you name a tier, or a model without one. A role bound to its own model refuses a tier that differs."},
"tier_reason":{"type":"string","description":"One line on why this tier, recorded with the launch."},
"escalates":{"type":"string","description":"The failed attempt (handle or lane ID) this launch escalates, when the project's escalation rule sends a failed task to a higher tier. Name a tier above that attempt's: the same or a lower tier is refused. Not for a crash, a CLI error, a limit or an expired login: relaunch those at the same tier with atc_relaunch."},
"findings":{"type":"string","maxLength":3072,"description":"With escalates: what the failed attempt tried, what failed, and the last review's points, at most 3 KB. The console puts it at the end of the opening prompt."},
"mode":{"type":"string","enum":["worktree","checkout","directory"],"description":"worktree (the default) gives the worker a new worktree of its own; checkout runs it in the repository's checkout; directory runs it in the directory you name, as it is."},
"directory":{"type":"string","description":"The worker's working directory on the machine: an absolute path to an existing directory, such as a worktree that is already set up. Naming it implies mode directory; the worker runs on that directory's own branch, so name no branch."},
"add_dirs":{"type":"array","maxItems":8,"items":{"type":"string"},"description":"Extra directories the worker's CLI may use: absolute paths of your project's checkouts or worktrees on that machine (a sibling repository, say). Codex may write in them."},
"folder":{"type":"string","description":"One of the project's folders, by slug (atc_project lists them): the worker runs in the folder's path on that machine, as a directory launch. Name no directory, branch or other mode with it."},
"folders":{"type":"array","maxItems":8,"items":{"type":"string"},"description":"Folders of the project, by slug, to give the worker beside its directory. Codex may write only a writable one; the opening prompt says which."},
"role":{"type":"string","description":"An on-demand role of the project, by slug (atc_project lists them): launch a session of that role instead of a worker, in the role's home and, unless you name them, on its machine and with its provider. Provider and model overrides require the role's coordinator_chooses setting; otherwise the role binds them. Random resolves at launch. Name no repository, directory, branch or issue with it."},
"for_lane":{"type":"string","description":"With role: the session (handle or lane ID) whose work the role's session serves, such as the worker whose review target a reviewer reviews. A role whose provider is other takes the provider that session is not."},
"stream":{"type":"string","description":"One of the project's streams, by slug (atc_project lists them): the item's stream. The worker reports to the stream's address, and its opening prompt says so, with the stream's paths and notes file. Omit it for work no stream claims; with for_lane the session takes the served session's stream."},
"lead":{"type":"boolean","description":"With stream: launch the stream's on-demand lead instead of a worker, a session with your coordinator rights over that stream alone, which launches the stream's workers and reports to you. Only the project's coordinator launches one, into a stream whose lead is on_demand, while the project allows leads and is under max_leads and max_leads_per_stream (atc_project shows them). A lead at lead_depth 3 may launch one sub-lead into its own stream. No role, for_lane or queue with it."},
"codex_config":{"type":"object","description":"Allowlisted Codex settings, Codex only: project_root_markers, a list of 1 to 16 file names that end the walk up to the project root, such as [\".git\",\"go.mod\"]. Every other key is refused.","properties":{"project_root_markers":{"type":"array","items":{"type":"string"},"minItems":1,"maxItems":16}},"additionalProperties":false}},
"required":["prompt"]}`
	stopSchema = `{"type":"object","properties":{
"lane_id":{"type":"string","description":"The worker to stop: its handle (such as codeatc-worker-3) or its lane ID, from atc_sessions or atc_launch."},
"mode":{"type":"string","enum":["graceful","kill"],"description":"graceful (the default) ends the process with SIGTERM, then SIGKILL after 10 seconds."}},
"required":["lane_id"]}`
	commandSchema = `{"type":"object","properties":{
"clear":{"type":"boolean","description":"Clear idle worker input without Enter; takes no command, instructions, when_idle or timeout."},
"lane_id":{"type":"string","description":"The worker to type at: its handle (such as codeatc-worker-3) or its lane ID, from atc_sessions or atc_launch."},
"command":{"type":"string","enum":["/compact","/clear","/new","/rename"],"description":"/compact (Claude Code and Codex), /clear (Claude Code; on Codex it is /new), /new (Codex) or /rename (Claude Code: the instructions are the new name)."},
"instructions":{"type":"string","description":"With /compact on Claude Code: what the summary should keep, one line of at most 1000 characters. With /rename: the new session name, at most 64 characters."},
"when_idle":{"type":"boolean","description":"Queue the command if the worker is not at its prompt: its machine types it the moment the worker reaches its prompt, before any message waiting for it. One per worker; a newer one replaces it. Not with /rename."},
"timeout":{"type":"string","description":"With when_idle: how long the command waits for the prompt, as a duration such as 45m or 2h; 30m by default, 1m to 24h."}},
"required":["lane_id"],"oneOf":[{"required":["command"]},{"required":["clear"]}]}`
	screenSchema = `{"type":"object","properties":{
"lane_id":{"type":"string","description":"The worker to read: its handle (such as codeatc-worker-3) or its lane ID, from atc_sessions or atc_launch."},
"lines":{"type":"integer","minimum":1,"maximum":300,"description":"How many lines of the bottom of the screen to read; 60 by default."}},
"required":["lane_id"]}`
	answerSchema = `{"type":"object","properties":{
"lane_id":{"type":"string","description":"The worker to answer: its handle (such as codeatc-worker-3) or its lane ID, from atc_sessions or atc_launch."},
"key":{"type":"string","description":"Keys to press, by tmux's names, separated by spaces: Down, Up, Left, Right, Enter, Escape, Tab, Space, Ctrl-C, or one character such as 1 or y (a menu's number or letter is a key). Not with text."},
"text":{"type":"string","description":"A line of text to type, for a question that asks for words. Needs enter:true to submit it. Not with key."},
"enter":{"type":"boolean","description":"Press Enter after the text."}},
"required":["lane_id"]}`
	projectSchema = `{"type":"object","properties":{
"project":{"type":"string","description":"A project's slug; your own project when absent."}}}`
)

// addCoordinatorTools registers atc_hosts, atc_launch, atc_stop, atc_command, atc_screen, atc_answer and atc_project. atcd forwards each as
// the session it finds at the socket, and the console allows launches, stops and commands to a project's
// coordinator only.
func addCoordinatorTools(server *mcpserver.Server, client *localapi.Client) {
	addQueueTools(server, client)
	server.Add(mcpserver.Tool{
		Name:        "atc_hosts",
		Description: "List the machines with their state, memory pressure, running sessions and workers, each provider's subscription headroom, and what blocks a launch on each.",
		InputSchema: json.RawMessage(hostsSchema),
		Handler: func(ctx context.Context, _ json.RawMessage) mcpserver.Result {
			hosts, err := client.Hosts(ctx)
			if err != nil {
				return failure(describeError(client, err))
			}
			return jsonResult(hosts)
		},
	})
	server.Add(mcpserver.Tool{
		Name:        "atc_launch",
		Description: "Start a worker of your project on a machine, in a worktree of its own of one of the project's repositories, with an opening prompt, or, with role, a session of one of the project's on-demand roles in the role's home. The console checks the project's autonomy level, kill switches and limits, and refuses with the reason; under the supervised level the launch waits for the owner's approval.",
		InputSchema: json.RawMessage(launchSchema),
		Handler:     func(ctx context.Context, args json.RawMessage) mcpserver.Result { return labLaunch(ctx, client, args) },
	})
	server.Add(mcpserver.Tool{
		Name:        "atc_stop",
		Description: "Stop a worker of your project, named by its handle or its lane ID. Its worktree stays until it is merged and removed.",
		InputSchema: json.RawMessage(stopSchema),
		Handler:     func(ctx context.Context, args json.RawMessage) mcpserver.Result { return labStop(ctx, client, args) },
	})
	server.Add(mcpserver.Tool{
		Name: "atc_command",
		Description: "Type a slash command at the prompt of an idle worker of your project, named by lane_id (its handle or its lane ID), as the owner would: /compact to " +
			"shrink the context of a worker whose context_pct (in atc_sessions) is high, or /clear (/new on Codex) to start it " +
			"afresh before you give it new work. Refused while the worker works or waits on a permission prompt, unless you pass " +
			"when_idle: then it is queued and typed the moment the worker reaches its prompt, before its messages, within the " +
			"timeout (30m by default). /rename <name> renames a Claude Code worker (in the console, Claude Code and Remote Control); it is " +
			"typed even while the worker works. Your own lane_id compacts (or renames) you: the console types it once this " +
			"turn ends and you are idle, so end your turn right after the call.",
		InputSchema: json.RawMessage(commandSchema),
		Handler:     func(ctx context.Context, args json.RawMessage) mcpserver.Result { return labCommand(ctx, client, args) },
	})
	server.Add(mcpserver.Tool{
		Name:        "atc_screen",
		Description: "Read the bottom of a worker's terminal (lane_id takes its handle or its lane ID): the question, menu or permission dialog it waits on. Then answer with atc_answer.",
		InputSchema: json.RawMessage(screenSchema),
		Handler:     func(ctx context.Context, args json.RawMessage) mcpserver.Result { return labScreen(ctx, client, args) },
	})
	server.Add(mcpserver.Tool{
		Name: "atc_answer",
		Description: "Answer a worker of your project (lane_id takes its handle or its lane ID) that waits on input (state waiting_for_input): a dialog choice by key (tmux key " +
			"names such as Down, Up, Enter, Escape, Tab), or a line of text with enter:true. Read the dialog with atc_screen first, " +
			"and answer only what the task and the owner's instructions allow; ask the owner (atc_send to owner) when unsure.",
		InputSchema: json.RawMessage(answerSchema),
		Handler:     func(ctx context.Context, args json.RawMessage) mcpserver.Result { return labAnswer(ctx, client, args) },
	})
	server.Add(mcpserver.Tool{
		Name:        "atc_project",
		Description: "Read your project's settings and limits, and what it uses of them now: live workers, launches in the last hour, pending approvals, and the kill switches.",
		InputSchema: json.RawMessage(projectSchema),
		Handler: func(ctx context.Context, args json.RawMessage) mcpserver.Result {
			var in struct {
				Project string `json:"project"`
			}
			if err := decodeArgs(args, &in); err != nil {
				return failure("the argument is project, a string")
			}
			settings, err := client.Project(ctx, in.Project)
			if err != nil {
				return failure(describeError(client, err))
			}
			return jsonResult(settings)
		},
	})
}

func labLaunch(ctx context.Context, client *localapi.Client, args json.RawMessage) mcpserver.Result {
	var in protocol.LabLaunch
	if err := decodeArgs(args, &in); err != nil {
		return failure("the arguments are machine, provider, repository, issue_ref, beads_issue, branch, name, prompt, model, mode and directory, all strings, add_dirs, a list of paths, codex_config, an object, folder, a slug, folders, a list of slugs, role, a slug, for_lane, a session, and stream, a slug")
	}
	in.LaunchID, in.Project = protocol.NewULID(), ""
	if err := in.Validate(); err != nil {
		return failure(err.Error())
	}
	reply, err := client.Launch(ctx, in)
	if err != nil {
		return failure(describeError(client, err))
	}
	return mcpserver.Result{Text: strings.TrimRight(launchText(reply), "\n")}
}

func labStop(ctx context.Context, client *localapi.Client, args json.RawMessage) mcpserver.Result {
	var in protocol.LabStop
	if err := decodeArgs(args, &in); err != nil {
		return failure("the arguments are lane_id and mode, both strings")
	}
	in.LaneID, in.ObservedConfirmed = laneArg(in.LaneID), false
	if err := in.Validate(); err != nil {
		return failure(err.Error())
	}
	reply, err := client.Stop(ctx, in)
	if err != nil {
		return failure(describeError(client, err))
	}
	return mcpserver.Result{Text: strings.TrimRight(stopText(reply), "\n")}
}

func labCommand(ctx context.Context, client *localapi.Client, raw json.RawMessage) mcpserver.Result {
	var args struct {
		protocol.LabCommand
		Timeout string `json:"timeout"`
	}
	if err := decodeArgs(raw, &args); err != nil {
		return failure("the arguments are lane_id, command, instructions and timeout, all strings, and when_idle, a boolean")
	}
	in := args.LabCommand
	in.LaneID = laneArg(in.LaneID)
	if args.Timeout != "" {
		timeout, err := time.ParseDuration(args.Timeout)
		if err != nil || timeout <= 0 {
			return failure(fmt.Sprintf("timeout %q is not a duration such as 45m or 2h", args.Timeout))
		}
		in.TimeoutMs = max(timeout.Milliseconds(), 1)
	}
	if err := in.Validate(); err != nil {
		return failure(err.Error())
	}
	reply, err := client.Command(ctx, in)
	if err != nil {
		return failure(describeError(client, err))
	}
	return mcpserver.Result{Text: strings.TrimRight(commandText(reply), "\n")}
}

func labScreen(ctx context.Context, client *localapi.Client, args json.RawMessage) mcpserver.Result {
	var in protocol.LabScreen
	if err := decodeArgs(args, &in); err != nil {
		return failure("the arguments are lane_id, a string, and lines, a number")
	}
	in.LaneID = laneArg(in.LaneID)
	if err := in.Validate(); err != nil {
		return failure(err.Error())
	}
	reply, err := client.Screen(ctx, in)
	if err != nil {
		return failure(describeError(client, err))
	}
	return mcpserver.Result{Text: strings.TrimRight(screenText(reply), "\n")}
}

func labAnswer(ctx context.Context, client *localapi.Client, args json.RawMessage) mcpserver.Result {
	var in protocol.LabAnswer
	if err := decodeArgs(args, &in); err != nil {
		return failure("the arguments are lane_id, key and text, strings, and enter, a boolean")
	}
	in.LaneID = laneArg(in.LaneID)
	if err := in.Validate(); err != nil {
		return failure(err.Error())
	}
	reply, err := client.Answer(ctx, in)
	if err != nil {
		return failure(describeError(client, err))
	}
	return mcpserver.Result{Text: strings.TrimRight(answerText(in, reply), "\n")}
}

// decodeArgs reads a tool's arguments; absent arguments are an empty object.
func decodeArgs(args json.RawMessage, v any) error {
	if len(args) == 0 || string(args) == "null" {
		return nil
	}
	return json.Unmarshal(args, v)
}

// jsonResult is a tool result of indented JSON.
func jsonResult(v any) mcpserver.Result {
	text, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return failure(err.Error())
	}
	return mcpserver.Result{Text: string(text)}
}

// launchText says what the console did with a launch.
func launchText(r protocol.LabLaunchReply) string {
	text := launchLine(r)
	if r.Placement != "" {
		// Where the console placed a launch that named no machine, and why (coordinators.md, "Automatic placement").
		text += r.Placement + "\n"
	}
	return text
}

// launchLine is the launch answer's first line.
func launchLine(r protocol.LabLaunchReply) string {
	if r.Queued {
		var reasons []string
		for _, reason := range r.Reasons {
			reasons = append(reasons, reason.Message)
		}
		return fmt.Sprintf("queued launch %s (queue %s, position %d); expires at %s: %s\n", r.LaunchID, r.QueueID, r.Position, clock(r.ExpiresAt), strings.Join(reasons, "; "))
	}
	if r.Status == "expired" || r.Status == "canceled" || r.Status == "failed" {
		return fmt.Sprintf("queued launch %s is %s (queue %s)\n", r.LaunchID, r.Status, r.QueueID)
	}

	if r.Status == protocol.LabAwaitingApproval {
		return fmt.Sprintf("awaiting the owner's approval %s (launch %s on %s, project %s); it expires at %s. "+
			"The console tells you when the owner decides.\n", r.ApprovalID, r.LaunchID, r.Machine, r.Project, clock(r.ExpiresAt))
	}
	repeat := ""
	if !r.Created {
		repeat = " (the console had this launch already)"
	}
	if r.WorktreePath != "" {
		repeat += ", worktree " + r.WorktreePath
	}
	return fmt.Sprintf("launched lane:%s on %s, project %s, generation %d, state %s%s\n",
		r.LaneID, r.Machine, r.Project, r.Generation, r.State, repeat)
}

// commandText says what a command typed. The reply names the worker's handle, when the console gives one, beside
// its lane ID.
func commandText(r protocol.LabCommandReply) string {
	if r.Clear {
		return fmt.Sprintf("cleared input of lane:%s: %q\n", r.LaneID, r.Cleared)
	}
	generation := fmt.Sprintf("generation %d", r.Generation)
	if r.Handle != "" {
		generation = "handle " + r.Handle + ", " + generation
	}
	if r.Queued && r.CommandID != "" {
		text := fmt.Sprintf("queued %s for lane:%s (%s) as command %s: its machine types it the moment the worker "+
			"is at its prompt, before its messages, or drops it at %s\n",
			r.Command, r.LaneID, generation, r.CommandID, time.UnixMilli(r.ExpiresAt).Format(time.RFC3339))
		if r.ReplacedCommandID != "" {
			text += fmt.Sprintf("it replaced %s (command %s), which was still waiting\n", r.ReplacedCommand, r.ReplacedCommandID)
		}
		return text
	}
	if r.Queued {
		self := "lane:" + r.LaneID
		if r.Handle != "" {
			self += ", handle " + r.Handle
		}
		text := fmt.Sprintf("queued %s for yourself (%s): the console types it once this turn ends and you are idle, so end your turn now\n", r.Command, self)
		if r.ReplacedCommand != "" {
			text += fmt.Sprintf("it replaced your %s, which was still waiting: you have not been at your prompt since you asked; "+
				"if you still are not within an hour of the first request, it is dropped and you are told\n", r.ReplacedCommand)
		}
		return text
	}
	return fmt.Sprintf("typed %s at the prompt of lane:%s (%s)\n", r.Command, r.LaneID, generation)
}

// screenText is the bottom of a worker's screen, under a line that says whose it is and what the worker does.
func screenText(r protocol.LabScreenReply) string {
	state := r.State
	if r.StateReason != "" {
		state += " (" + r.StateReason + ")"
	}
	return fmt.Sprintf("lane:%s, generation %d, %s:\n%s\n", r.LaneID, r.Generation, state, r.Lines)
}

// answerText says what an answer typed, without the text itself.
func answerText(in protocol.LabAnswer, r protocol.LabAnswerReply) string {
	what := "text"
	if in.Key != "" {
		what = "keys " + in.Key
	} else if in.Enter {
		what = "text and Enter"
	}
	return fmt.Sprintf("typed %s at lane:%s (generation %d)\n", what, r.LaneID, r.Generation)
}

// stopText says what a stop changed.
func stopText(r protocol.LabStopReply) string {
	if !r.Changed {
		return fmt.Sprintf("lane:%s is %s; nothing changed\n", r.LaneID, r.State)
	}
	if r.State == "ended" {
		return fmt.Sprintf("lane:%s ended (%s)\n", r.LaneID, r.EndReason)
	}
	return fmt.Sprintf("lane:%s is stopping (%s)\n", r.LaneID, r.StopMode)
}
