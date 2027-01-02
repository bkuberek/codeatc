package demo

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/bkuberek/codeatc/internal/demo/actor"
	"github.com/bkuberek/codeatc/internal/protocol"
)

// scripts are the parts sessions play, by name (demo.md, "Scripts"). Every line they print is invented.
func scripts() map[string]script {
	return map[string]script{
		"harbor-coordinator": harborCoordinator,
		"lumen-coordinator":  lumenCoordinator,
		"coordinator-watch":  coordinatorWatch,
		"coordinator-idle":   coordinatorIdle,
		"worker-busy":        workerBusy,
		"worker-finished":    workerFinished,
		"worker-stopped":     workerStopped,
		"worker-permission":  workerPermission,
		"worker-asks-owner":  workerAsksOwner,
		"planner-idle":       plannerIdle,
		"planner-busy":       plannerBusy,
		"owner-explore":      ownerExplore,
		"owner-idle":         ownerIdle,
		"story-worker-118":   storyWorker118,
		"story-worker-119":   storyWorker119,
		"story-reviewer":     storyReviewer,
	}
}

// task is what a worker of an item reads, changes and checks.
type task struct {
	read  []string
	file  string
	diff  string
	check string
	pass  string
}

// taskOf invents the work of a session's item.
func taskOf(s Session) task {
	switch s.Project {
	case "harbor":
		return task{
			read: []string{"internal/orders/handler.go", "internal/stock/reserve.go", "internal/payments/intent.go"},
			file: "internal/payments/idempotency.go",
			diff: "@@ -12,6 +12,14 @@ func (s *Service) Create(ctx context.Context, in Intent) (Payment, error) {\n" +
				"+\tif key := in.IdempotencyKey; key != \"\" {\n" +
				"+\t\tif prior, ok, err := s.keys.Find(ctx, key); err != nil {\n" +
				"+\t\t\treturn Payment{}, err\n" +
				"+\t\t} else if ok {\n" +
				"+\t\t\treturn prior, nil\n" +
				"+\t\t}\n" +
				"+\t}\n" +
				" \tp, err := s.repo.Insert(ctx, in)",
			check: "go test ./internal/... -count=1",
			pass:  "ok  \texample.com/harbor-api/internal/orders\t0.412s\nok  \texample.com/harbor-api/internal/payments\t1.087s\nok  \texample.com/harbor-api/internal/stock\t0.233s",
		}
	case "lumen":
		return task{
			read: []string{"src/combobox/Combobox.tsx", "src/datepicker/Calendar.tsx", "tokens/color.json"},
			file: "src/datepicker/Calendar.tsx",
			diff: "@@ -40,7 +40,15 @@ export function Calendar({ value, onChange }: CalendarProps) {\n" +
				"-  const onKeyDown = () => {};\n" +
				"+  const onKeyDown = (e: KeyboardEvent<HTMLDivElement>) => {\n" +
				"+    const step = { ArrowLeft: -1, ArrowRight: 1, ArrowUp: -7, ArrowDown: 7 }[e.key];\n" +
				"+    if (step === undefined) return;\n" +
				"+    e.preventDefault();\n" +
				"+    setFocused((d) => addDays(d, step));\n" +
				"+  };",
			check: "pnpm vitest run src/datepicker",
			pass:  " ✓ src/datepicker/Calendar.test.tsx (14 tests) 311ms\n Test Files  1 passed (1)\n      Tests  14 passed (14)",
		}
	case "tidewater":
		return task{
			read: []string{"tidewater/rollup.py", "tidewater/ingest/events.py", "migrations/0031_rollups.sql"},
			file: "tidewater/rollup.py",
			diff: "@@ -18,6 +18,11 @@ def backfill(conn, start, end):\n" +
				"+    for hour in hours(start, end):\n" +
				"+        conn.execute(ROLLUP_SQL, {\"hour\": hour})\n" +
				"+        log.info(\"rolled up\", hour=hour.isoformat())\n" +
				"+    conn.commit()\n" +
				"+    return (end - start) // timedelta(hours=1)",
			check: "uv run pytest tests/test_rollup.py -q",
			pass:  "........................                                   [100%]\n24 passed in 2.18s",
		}
	case "quill":
		return task{
			read: []string{"src/main.rs", "src/search/index.rs", "Cargo.toml"},
			file: "src/search/index.rs",
			diff: "@@ -9,6 +9,12 @@ impl Index {\n" +
				"+    pub fn to_wasm_bytes(&self) -> Vec<u8> {\n" +
				"+        let mut out = Vec::with_capacity(self.terms.len() * 8);\n" +
				"+        for (term, docs) in &self.terms {\n" +
				"+            write_term(&mut out, term, docs);\n" +
				"+        }\n" +
				"+        out\n" +
				"+    }",
			check: "cargo test search::",
			pass:  "running 9 tests\n.........\ntest result: ok. 9 passed; 0 failed; 0 ignored; finished in 0.04s",
		}
	}
	return task{
		read: []string{"app/sync/queue.ts", "app/sync/worker.ts", "app/screens/Inspection.tsx"},
		file: "app/sync/queue.ts",
		diff: "@@ -6,5 +6,8 @@ export interface Pending {\n" +
			"-export function nextDelay(p: Pending): number {\n" +
			"-  return Math.min(60_000, 1000 * 2 ** p.attempts);\n" +
			"+export function nextDelay(p: Pending, jitter = Math.random): number {\n" +
			"+  const base = Math.min(60_000, 1000 * 2 ** p.attempts);\n" +
			"+  return Math.round(base * (0.8 + 0.4 * jitter()));\n" +
			" }",
		check: "npx jest app/sync",
		pass:  "PASS app/sync/queue.test.ts\n  ✓ backs off exponentially (3 ms)\n  ✓ caps the delay at a minute (1 ms)\nTests:       6 passed, 6 total",
	}
}

func readTool(s Session, file string) string {
	if s.Provider == protocol.ProviderCodex {
		return "Ran sed -n '1,120p' " + file
	}
	return "Read(" + file + ")"
}

func shellTool(s Session, cmd string) string {
	if s.Provider == protocol.ProviderCodex {
		return "Ran " + cmd
	}
	return "Bash(" + cmd + ")"
}

// cycle is one round of a worker's work on its item: read, change, test.
func cycle(p *play, round int) bool {
	s := p.part()
	t := taskOf(s)
	file := t.read[round%len(t.read)]
	if !p.work("Reading "+filepath.Base(file), 3*time.Second) {
		return false
	}
	p.tool(readTool(s, file), fmt.Sprintf("Read %d lines", 60+round*17%140))
	if !p.work("Thinking", 4*time.Second) {
		return false
	}
	p.diff(t.file, t.diff)
	if !p.work("Running the tests", 5*time.Second) {
		return false
	}
	p.tool(shellTool(s, t.check), t.pass)
	return true
}

func workerBusy(p *play) {
	s := p.part()
	p.sleep(time.Duration(len(s.Key)%5) * 700 * time.Millisecond)
	// The steps differ by session, so the radar shows busy workers at different distances; a worker comes in one
	// step a round and stays a step short of done.
	total, done := 5+len(s.Key)%4, len(s.Key)%3
	p.steps("in_progress", "Picked up "+s.Issue+"; reading the code", done, total)
	for round := 0; p.alive(); round++ {
		if !cycle(p, round) {
			return
		}
		done = min(total-1, done+1)
		if s.Key == "harbor-112" {
			p.send("planner:harbor", "hb-112: payment idempotency tests pass; checking retries next.", "notice")
		}
		if s.Key == "lumen-024" && round%8 == 0 {
			askCheck(p)
		}
		switch round % 3 {
		case 0:
			p.say("The change holds for the happy path. Next: the error cases and a test for each.")
			p.steps("", fmt.Sprintf("Round %d: core change in, %d tests green", round+1, 9+round*3), done, total)
		case 1:
			p.say("Edge cases covered. Tidying names and comments before the next pass.")
		default:
			p.say("Rebased on main; nothing conflicts.")
		}
	}
}

// askCheck has a worker ask its coordinator to check something on a phone, with the notes attached and an expiry
// within the hour: the coordinator leaves it, so it waits on the coordinator on the Approvals page, where the owner
// can answer in its place.
func askCheck(p *play) {
	s := p.part()
	var files []string
	if cwd := p.cwd(); cwd != "" {
		path := filepath.Join(cwd, "docs", "datepicker-keys.md")
		_ = os.MkdirAll(filepath.Dir(path), 0o755)
		if os.WriteFile(path, []byte(datepickerNotes), 0o644) == nil {
			files = append(files, path)
		}
	}
	p.tool("atc_ask", "Asking the coordinator to check the date picker on a phone")
	body := map[string]any{"id": protocol.NewULID(), "question": "Do the date picker's keys work on a phone with a keyboard?", "kind": "check",
		"options": []string{"Yes, they work", "No, something is off"}, "item": s.Issue, "files": files, "expires_in_ms": int64(45 * time.Minute / time.Millisecond),
		"detail": "Arrow keys move a day, Page Up and Page Down a month, Home and End the week. The notes list what to press and what to expect."}
	var asked protocol.AskReply
	if err := p.call(actor.CallAsk, body, &asked); err != nil {
		p.d.log.Info("demo: the check was refused", "error", err)
		return
	}
	p.say("Asked the coordinator to check the keys on a phone; carrying on meanwhile.")
}

func workerFinished(p *play) {
	s := p.part()
	p.steps("in_progress", "Picked up "+s.Issue, 1, 3)
	if !cycle(p, 0) {
		return
	}
	p.tool(shellTool(s, "gh pr create --fill"), "https://github.com/example/"+repoOf(s)+"/pull/"+prOf(s.Issue))
	p.steps("done", "Merged as #"+prOf(s.Issue), 3, 3)
	p.say("Done: the change is merged and the item is closed.")
	p.idle()
	// atcd watches a new pane for 30 seconds; a session that ends sooner reads as a failed launch.
	p.sleep(40 * time.Second)
	p.exit("")
}

func workerStopped(p *play) {
	p.progress("in_progress", "Picked up "+p.part().Issue)
	if !cycle(p, 0) {
		return
	}
	p.say("Waiting for the incremental build to settle before the next change.")
	p.idle()
	p.sleep(40 * time.Second)
	if p.d.owner != nil {
		if err := p.d.owner.stop(p.ctx, p.l.id); err != nil {
			p.d.log.Debug("demo: the stop was refused", "error", err)
		}
	}
}

func workerPermission(p *play) {
	s := p.part()
	p.steps("in_progress", "Picked up "+s.Issue, 2, 6)
	for round := 0; p.alive(); round++ {
		if !cycle(p, round) {
			return
		}
		p.waiting(protocol.StateReasonAwaitingPermission, "\033[1m\033[33m⚠ Permission needed\033[0m\n"+
			"  Bash(pnpm playwright test --update-snapshots)\n"+
			"  This command rewrites 38 snapshot files.\n\n"+
			"  ❯ 1. Yes\n    2. Yes, and don't ask again for this command\n    3. No, and tell Claude what to do differently")
		p.drain()
		if _, ok := p.input(10 * time.Minute); !ok {
			return
		}
		p.tool(shellTool(s, "pnpm playwright test --update-snapshots"), "38 snapshots updated")
	}
}

// workerAsksOwner asks a question with an HTML artifact, which its coordinator escalates to the owner, and waits
// for the answer.
func workerAsksOwner(p *play) {
	s := p.part()
	p.steps("in_progress", "Picked up "+s.Issue+"; measuring storage", 1, 4)
	questions := []struct{ q, detail string }{
		{"Which retention window should raw station events have?", "Rollups keep every hour forever; this is only the raw events. The attached table has the storage and the monthly cost of each window."},
		{"May the backfill run during business hours?", "It reads 9 days of raw events and doubles the load on the primary for about 40 minutes."},
	}
	for round := 0; p.alive(); round++ {
		if !cycle(p, round) {
			return
		}
		q := questions[round%len(questions)]
		options := []string{"30 days", "90 days", "1 year"}
		var files []string
		if cwd := p.cwd(); round%2 == 0 && cwd != "" {
			path := filepath.Join(cwd, "docs", "retention.html")
			_ = os.MkdirAll(filepath.Dir(path), 0o755)
			if os.WriteFile(path, []byte(retentionArtifact), 0o644) == nil {
				files = append(files, path)
			}
		} else {
			options = []string{"Yes, now", "After 18:00", "On Saturday"}
		}
		p.tool("atc_ask", "Asking the coordinator: "+q.q)
		var asked protocol.AskReply
		// The first question is a decision with the table attached, the second an approval; both name the worker's item.
		kind := "decision"
		if round%2 == 1 {
			kind = "approval"
		}
		body := map[string]any{"id": protocol.NewULID(), "question": q.q, "options": options, "detail": q.detail, "kind": kind, "files": files, "item": s.Issue}
		if err := p.call(actor.CallAsk, body, &asked); err != nil {
			p.d.log.Info("demo: the question was refused", "error", err)
			p.idle()
			p.sleep(time.Minute)
			continue
		}
		p.say("I asked the coordinator; this needs the owner's call. Waiting for the answer.")
		p.idle()
		p.d.escalate(p.ctx, s.Project, asked.RequestID)
		p.drain()
		// The coordinator's escalation tells the asker too; only a message that names an option is the answer.
		answer := ""
		for answer == "" {
			text, ok := p.input(30 * time.Minute)
			if !ok {
				return
			}
			for _, o := range options {
				if strings.Contains(text, o) {
					answer = o
				}
			}
		}
		p.say("The owner chose " + answer + ". Applying it and finishing the item.")
		if !p.work("Updating the retention job", 6*time.Second) {
			return
		}
		p.steps("in_progress", "Owner answered; applying the decision", 3, 4)
		p.idle()
		if !p.sleep(45 * time.Second) {
			return
		}
	}
}

func firstLineOf(text string) string {
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimSpace(line)
		if line != "" && !strings.HasPrefix(line, "[atc") && !strings.HasPrefix(line, "---") {
			if len(line) > 120 {
				line = line[:117] + "..."
			}
			return line
		}
	}
	return "noted"
}

// coordinatorWatch is a coordinator that waits, escalates the questions its workers ask, and checks in now and
// then.
func coordinatorWatch(p *play) {
	s := p.part()
	p.say("Coordinating " + projectName(s.Project) + ". Two workers are on the board; I check in every few minutes.")
	p.idle()
	for p.alive() {
		text, ok := p.input(3 * time.Minute)
		if !ok {
			if !p.alive() {
				return
			}
			if !p.work("Checking the board", 4*time.Second) {
				return
			}
			p.tool(shellTool(s, "bd list --status in_progress"), "tw-31  Retention policy for raw events   in_progress\ntw-28  Backfill the hourly rollups       in_progress")
			p.idle()
			continue
		}
		if !p.work("Reading the message", 3*time.Second) {
			return
		}
		p.say("Noted: " + firstLineOf(text))
		p.idle()
	}
}

func coordinatorIdle(p *play) {
	s := p.part()
	p.say("All " + projectName(s.Project) + " work is staffed. Next check at the top of the hour.")
	p.idle()
	<-p.ctx.Done()
}

// lumenCoordinator works under supervised autonomy: its launches wait for the owner's approval.
func lumenCoordinator(p *play) {
	s := p.part()
	p.user("Plan the next Lumen tasks and staff what is ready.")
	if !p.work("Reading odd/tasks", 5*time.Second) {
		return
	}
	p.tool("Ran ls odd/tasks", "LUM-019-dark-surfaces.md\nLUM-021-combobox-async.md\nLUM-022-focus-rings.md\nLUM-023-visual-snapshots.md\nLUM-024-datepicker-keys.md")
	p.say("LUM-022 is ready and unblocks LUM-023. Launching a worker on nova; the project is supervised, so this waits for the owner.")
	asked := false
	for p.alive() {
		if !asked {
			var reply protocol.LabLaunchReply
			err := p.call(actor.CallLaunch, protocol.LabLaunch{
				Machine: "nova", Provider: protocol.ProviderClaude, Project: s.Project, IssueRef: "LUM-022", Model: "sonnet", Queue: true, TTL: "30m",
				Prompt: "Make the focus rings pass WCAG 2.2 (LUM-022). Report with atc_progress; open a PR when the visual tests pass.",
			}, &reply)
			switch {
			case err != nil:
				p.tool("atc_launch", "refused: "+err.Error())
			case reply.ApprovalID != "":
				p.tool("atc_launch", "Waiting for approval "+reply.ApprovalID+" (supervised)")
				p.d.watchLaunch(reply, Session{Key: "lumen-022", Project: "lumen", Part: PartWorker, Machine: "nova", Provider: "claude", Model: "sonnet", Issue: "LUM-022", Script: "worker-busy"})
			default:
				p.tool("atc_launch", "Launched "+reply.Handle+" on nova")
				if reply.LaneID != "" {
					p.d.assign(reply.LaneID, Session{Key: "lumen-022", Project: "lumen", Part: PartWorker, Machine: "nova", Provider: "claude", Model: "sonnet", Issue: "LUM-022", Script: "worker-busy"})
				}
			}
			asked = true
		}
		p.idle()
		select {
		case <-p.ctx.Done():
			return
		case <-p.d.story.runs():
			asked = !p.d.story.wantApproval()
		}
	}
}

func plannerIdle(p *play) {
	s := p.part()
	p.user("Split the payments epic into issues of a day or less.")
	if !p.work("Reading the epic", 4*time.Second) {
		return
	}
	p.tool(shellTool(s, "bd show hb-112"), "hb-112  Idempotency keys for POST /v1/payments  [P1 feature]\n  blocks: hb-120, hb-122")
	p.say("Filed hb-120 and hb-122 behind hb-112, and moved the gRPC spike to deferred. The backlog is groomed.")
	p.idle()
	<-p.ctx.Done()
}

func plannerBusy(p *play) {
	s := p.part()
	p.user("Draft the 0.13 release plan from the task files.")
	for round := 0; p.alive(); round++ {
		if !p.work("Reading tasks", 5*time.Second) {
			return
		}
		p.tool(shellTool(s, "ls tasks"), "Q-5-incremental.md\nQ-7-wasm-search.md\nQ-8-admonitions.md\nQ-9-versions.md")
		if !p.work("Writing the plan", 7*time.Second) {
			return
		}
		p.diff("docs/release-0.13.md", "@@ -1,3 +1,9 @@\n # 0.13\n+\n+- Search runs in WebAssembly (Q-7): the index ships with the site.\n+- Admonitions (Q-8): note, tip, warning.\n+- A version switcher (Q-9), behind a flag.\n+\n+Target: two weeks after Q-7 lands.")
		p.say("The plan is drafted. Q-9 depends on the URL scheme; flagged it for the owner.")
		p.idle()
		if !p.sleep(20 * time.Second) {
			return
		}
	}
}

func ownerExplore(p *play) {
	s := p.part()
	p.user("Why do inspections queue for minutes after the signal comes back?")
	for round := 0; p.alive(); round++ {
		if !cycle(p, round) {
			return
		}
		if round == 0 {
			p.say("The queue backs off on every failure, and nothing resets the delay when the network returns. Jitter and a reset on reconnect fix both.")
		}
		if round%2 == 1 {
			p.idle()
			if !p.sleep(15 * time.Second) {
				return
			}
		}
		_ = s
	}
}

func ownerIdle(p *play) {
	s := p.part()
	p.user("Sketch an offline-first sync protocol for the inspection photos.")
	if !p.work("Thinking", 6*time.Second) {
		return
	}
	p.say("Photos go in a content-addressed queue; metadata syncs first so an inspection is complete before its photos land.\nI wrote the sketch to docs/sync-photos.md.")
	p.tool(shellTool(s, "wc -l docs/sync-photos.md"), "84 docs/sync-photos.md")
	p.idle()
	<-p.ctx.Done()
}

func repoOf(s Session) string {
	if s.Repo != "" {
		return s.Repo
	}
	for _, p := range Projects {
		if p.Slug == s.Project && len(p.Repos) > 0 {
			return p.Repos[0].Slug
		}
	}
	return s.Project
}

// prOf invents a pull request number for an item.
func prOf(issue string) string {
	n := 0
	for _, r := range issue {
		n = n*31 + int(r)
	}
	return fmt.Sprint(180 + n%90)
}
