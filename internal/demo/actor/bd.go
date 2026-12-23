package actor

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// IssuesFile is where the demo keeps a checkout's Beads-shaped issues, in bd's JSON field names.
const IssuesFile = ".beads/demo-issues.json"

// bdMain answers the read-only queries atcd's Beads reader makes (work.md, "Beads") from the checkout's
// IssuesFile: `bd --readonly --json -C <checkout> list|ready|show ...`. It refuses every other command, as
// --readonly would.
func bdMain(args []string, stdout, stderr io.Writer) int {
	checkout := "."
	var rest []string
	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "--readonly", "--json":
		case "-C":
			if i+1 < len(args) {
				checkout = args[i+1]
				i++
			}
		default:
			rest = append(rest, args[i])
		}
	}
	if len(rest) == 0 {
		fmt.Fprintln(stderr, "Error: no command")
		return 1
	}
	raw, err := os.ReadFile(filepath.Join(checkout, IssuesFile))
	if err != nil {
		fmt.Fprintln(stderr, "Error: no beads database found")
		return 1
	}
	var issues []map[string]any
	if err := json.Unmarshal(raw, &issues); err != nil {
		fmt.Fprintln(stderr, "Error: the database is damaged")
		return 1
	}
	status := func(issue map[string]any) string { s, _ := issue["status"].(string); return s }
	var out []map[string]any
	switch rest[0] {
	case "list":
		wantClosed := flagValue(rest, "--status") == "closed"
		since, _ := time.Parse("2006-01-02", flagValue(rest, "--closed-after"))
		for _, issue := range issues {
			closed := status(issue) == "closed"
			if closed != wantClosed {
				continue
			}
			if closed && !since.IsZero() {
				at, _ := time.Parse(time.RFC3339, fmt.Sprint(issue["closed_at"]))
				if at.Before(since) {
					continue
				}
			}
			out = append(out, issue)
		}
	case "ready":
		open := map[string]bool{}
		for _, issue := range issues {
			if status(issue) != "closed" {
				open[fmt.Sprint(issue["id"])] = true
			}
		}
		for _, issue := range issues {
			if status(issue) == "open" && !blockedBy(issue, open) {
				out = append(out, issue)
			}
		}
	case "show":
		if len(rest) < 2 {
			fmt.Fprintln(stderr, "Error: show needs an ID")
			return 1
		}
		for _, issue := range issues {
			if fmt.Sprint(issue["id"]) == rest[1] {
				out = append(out, issue)
			}
		}
		if len(out) == 0 {
			fmt.Fprintf(stderr, "Error: issue %s not found\n", rest[1])
			return 1
		}
	default:
		fmt.Fprintln(stderr, "Error: the database is open read-only")
		return 1
	}
	if out == nil {
		out = []map[string]any{}
	}
	w := bufio.NewWriter(stdout)
	defer func() { _ = w.Flush() }()
	_ = json.NewEncoder(w).Encode(out)
	return 0
}

// blockedBy reports whether an issue depends on an issue that is still open.
func blockedBy(issue map[string]any, open map[string]bool) bool {
	deps, _ := issue["dependencies"].([]any)
	for _, d := range deps {
		dep, _ := d.(map[string]any)
		kind := fmt.Sprint(dep["type"])
		if (kind == "blocks" || kind == "waits-for") && open[fmt.Sprint(dep["depends_on_id"])] {
			return true
		}
	}
	return false
}

// shellMain is the shell of a machine terminal in the demo: a prompt with the invented machine's name that echoes
// what is typed, and answers a few commands with invented output, so a machine terminal shows nothing of the host
// the demo runs on.
func shellMain(in io.Reader, out io.Writer) int {
	machine := os.Getenv(EnvMachine)
	if machine == "" {
		machine = "demo"
	}
	prompt := fmt.Sprintf("%sdev@%s%s:%s~%s$ ", green, machine, reset, blue, reset)
	fmt.Fprint(out, prompt)
	lines := bufio.NewScanner(in)
	for lines.Scan() {
		cmd := strings.TrimSpace(lines.Text())
		switch cmd {
		case "":
		case "exit", "logout":
			return 0
		case "uptime":
			fmt.Fprintf(out, " %s up 12 days,  4:07,  1 user,  load average: 0.84, 0.91, 1.02\r\n", time.Now().Format("15:04:05"))
		case "hostname":
			fmt.Fprintf(out, "%s\r\n", machine)
		case "ls":
			fmt.Fprint(out, "development  notes  scratch\r\n")
		default:
			fmt.Fprintf(out, "%s: demo shell: try uptime, hostname or ls\r\n", strings.Fields(cmd)[0])
		}
		fmt.Fprint(out, prompt)
	}
	return 0
}
