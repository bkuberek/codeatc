package main

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Run the actual workflow shell without a token or network. Unknown gh calls fail closed.
const fakeGH = `#!/usr/bin/env bash
set -euo pipefail
endpoint=
for arg; do
  case "$arg" in repos/*) endpoint=$arg; break ;; esac
done
printf '%s\n' "$endpoint" >>"$FIXTURE/calls"
case "$endpoint" in
  */attempts/[0-9]|*/attempts/[0-9][0-9]) cat "$FIXTURE/run.json" ;;
  */jobs\?*) cat "$FIXTURE/jobs.jsonl" ;;
  */artifacts\?*) cat "$FIXTURE/artifacts.jsonl" ;;
  */artifacts/10/zip) cat "$FIXTURE/artifact.zip" ;;
  */artifacts/11/zip) cat "$FIXTURE/selection.zip" ;;
  */artifacts/12/zip) echo 'unexpected provenance attempt' >&2; exit 1 ;;
  */labels/*) echo '{}' ;;
  */issues\?*) cat "$FIXTURE/open.jsonl" ;;
  */issues|*/comments)
    cat >"$FIXTURE/request.json"
    jq -c . "$FIXTURE/request.json" >>"$FIXTURE/writes.jsonl"
    if [[ $FAIL_WRITE == 1 && ! -e $FIXTURE/failed ]]; then
      touch "$FIXTURE/failed"; echo 'gh: HTTP 422 fixture failure' >&2; exit 1
    fi
    echo 42 ;;
  *) echo "unexpected API call: $endpoint" >&2; exit 1 ;;
esac
`

type ledgerFixture struct {
	dir, script string
	attempt     string
}

func writeFixture(t *testing.T, path string, data []byte) {
	t.Helper()
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
}

func newLedgerFixture(t *testing.T, stream string) ledgerFixture {
	t.Helper()
	dir := t.TempDir()
	workflow, err := os.ReadFile("../../.github/workflows/ci-failures.yml")
	if err != nil {
		t.Fatal(err)
	}
	_, script, ok := strings.Cut(string(workflow), "        run: |\n")
	if !ok {
		t.Fatal("missing workflow shell")
	}
	var shell strings.Builder
	for _, line := range strings.Split(script, "\n") {
		shell.WriteString(strings.TrimPrefix(line, "          "))
		shell.WriteByte('\n')
	}
	writeFixture(t, filepath.Join(dir, "ledger.sh"), []byte(shell.String()))
	writeFixture(t, filepath.Join(dir, "gh"), []byte(fakeGH))
	if err := os.Chmod(filepath.Join(dir, "gh"), 0o700); err != nil {
		t.Fatal(err)
	}
	f := ledgerFixture{dir: dir, script: filepath.Join(dir, "ledger.sh")}
	f.runRepo(t, "example/repo")
	f.put(t, "jobs.jsonl", `{"id":1,"name":"unit (sqlite)","conclusion":"failure"}`+"\n")
	f.put(t, "artifacts.jsonl", `{"id":10,"name":"go-test-json-unit-sqlite-attempt-1","expired":false,"size_in_bytes":100}`+"\n")
	f.put(t, "open.jsonl", "")
	var archive bytes.Buffer
	zw := zip.NewWriter(&archive)
	member, err := zw.Create("go-test.json")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := member.Write([]byte(stream)); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	writeFixture(t, filepath.Join(dir, "artifact.zip"), archive.Bytes())
	return f
}

func (f ledgerFixture) put(t *testing.T, name, value string) {
	t.Helper()
	writeFixture(t, filepath.Join(f.dir, name), []byte(value))
}

func (f ledgerFixture) runRepo(t *testing.T, repo string) {
	t.Helper()
	value, err := json.Marshal(map[string]any{"head_sha": strings.Repeat("a", 40), "head_branch": "topic", "event": "pull_request", "head_repository": map[string]string{"full_name": repo}})
	if err != nil {
		t.Fatal(err)
	}
	f.put(t, "run.json", string(value))
}

func (f ledgerFixture) read(t *testing.T, name string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(f.dir, name))
	if os.IsNotExist(err) {
		return ""
	}
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func (f ledgerFixture) run(t *testing.T, failWrite bool) error {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "bash", f.script)
	fail := "0"
	if failWrite {
		fail = "1"
	}
	attempt := f.attempt
	if attempt == "" {
		attempt = "1"
	}
	cmd.Env = append(os.Environ(), "PATH="+f.dir+string(os.PathListSeparator)+os.Getenv("PATH"), "GH_TOKEN=", "REPO=example/repo", "RUN_ID=123", "RUN_ATTEMPT="+attempt, "RUNNER_TEMP="+f.dir, "GITHUB_STEP_SUMMARY="+filepath.Join(f.dir, "summary"), "FIXTURE="+f.dir, "FAIL_WRITE="+fail)
	output, err := cmd.CombinedOutput()
	if err != nil {
		t.Logf("ledger: %v\n%s", err, output)
	}
	return err
}

func TestForkLedgerNeverWritesOrReadsArtifacts(t *testing.T) {
	for _, repo := range []string{"example/fork", "", "$(touch injected)"} {
		t.Run(repo, func(t *testing.T) {
			f := newLedgerFixture(t, mixedRun)
			f.runRepo(t, repo)
			if err := f.run(t, false); err != nil {
				t.Fatal(err)
			}
			if got := f.read(t, "calls"); got != "repos/example/repo/actions/runs/123/attempts/1\n" {
				t.Fatalf("fork made additional API calls: %s", got)
			}
			if !strings.Contains(f.read(t, "summary"), "Fork run: summary only") || f.read(t, "writes.jsonl") != "" {
				t.Fatal("fork did not remain summary-only")
			}
		})
	}
}

func TestLedgerTimeoutTracksPauseAndContinue(t *testing.T) {
	for _, name := range []string{"paused", "resumed"} {
		for _, conclusion := range []string{"failure", "timed_out", "cancelled"} {
			t.Run(name+"/"+conclusion, func(t *testing.T) {
				stream, err := os.ReadFile(filepath.Join("testdata", name+"-timeout.jsonl"))
				if err != nil {
					t.Fatal(err)
				}
				f := newLedgerFixture(t, string(stream))
				f.put(t, "jobs.jsonl", fmt.Sprintf("{\"id\":1,\"name\":\"unit (sqlite)\",\"conclusion\":%q}\n", conclusion))
				if err := f.run(t, false); err != nil {
					t.Fatal(err)
				}
				if conclusion == "cancelled" {
					if f.read(t, "writes.jsonl") != "" {
						t.Fatal("cancelled job recorded")
					}
					return
				}
				lines := strings.Split(strings.TrimSpace(f.read(t, "writes.jsonl")), "\n")
				if len(lines) != 1 || !strings.Contains(lines[0], `"title":"CI failure: TestHang in example.com/tr"`) {
					t.Fatalf("wrong timeout failures: %s", lines)
				}
			})
		}
	}
}

func TestLedgerContinuesAfterAPIErrorAndCapsBodies(t *testing.T) {
	for _, comment := range []bool{false, true} {
		t.Run(fmt.Sprint("comment=", comment), func(t *testing.T) {
			var stream strings.Builder
			for _, name := range []string{"TestA", "TestB", "TestC"} {
				output, err := json.Marshal(strings.Repeat("`", 5990) + "\u202e\u2066\x1b[31mend")
				if err != nil {
					t.Fatal(err)
				}
				fmt.Fprintf(&stream, "{\"Action\":\"output\",\"Package\":\"example.com/tr\",\"Test\":%q,\"Output\":%s}\n{\"Action\":\"fail\",\"Package\":\"example.com/tr\",\"Test\":%q}\n", name, output, name)
			}
			f := newLedgerFixture(t, stream.String())
			var jobs strings.Builder
			for i := range 10 {
				fmt.Fprintf(&jobs, "{\"id\":%d,\"name\":\"unit (sqlite)\",\"conclusion\":\"failure\"}\n", i+1)
			}
			jobs.WriteString("{\"id\":1,\"name\":\"unit (sqlite)\",\"conclusion\":\"failure\"}\n")
			f.put(t, "jobs.jsonl", jobs.String())
			if comment {
				f.put(t, "open.jsonl", "{\"number\":41,\"title\":\"CI failure: TestA in example.com/tr\"}\n")
			}
			if err := f.run(t, true); err == nil {
				t.Fatal("API error did not fail the ledger")
			}
			requests := strings.Split(strings.TrimSpace(f.read(t, "writes.jsonl")), "\n")
			if len(requests) != 3 {
				t.Fatalf("got %d requests, want all three", len(requests))
			}
			for _, request := range requests {
				var body struct{ Body string }
				if err := json.Unmarshal([]byte(request), &body); err != nil {
					t.Fatal(err)
				}
				if len(body.Body) >= 60000 || !strings.Contains(body.Body, "Additional job sections omitted") || strings.ContainsAny(body.Body, "\u202e\u2066\x1b") {
					t.Fatalf("unsafe or uncapped body (%d bytes)", len(body.Body))
				}
				if strings.Count(body.Body, "job/1)") != 1 || strings.Count(body.Body, "</details>") != strings.Count(body.Body, "<details>") {
					t.Fatal("duplicate jobs or broken output boundaries")
				}
			}
			summary := f.read(t, "summary")
			for _, want := range []string{"TestA in example.com/tr` not recorded", "TestB", "TestC", "#42 (opened)"} {
				if !strings.Contains(summary, want) {
					t.Errorf("summary lacks %q: %s", want, summary)
				}
			}
		})
	}
}

func TestLedgerSkipsOversizedArtifactBeforeDownload(t *testing.T) {
	f := newLedgerFixture(t, mixedRun)
	f.put(t, "artifacts.jsonl", `{"id":10,"name":"go-test-json-unit-sqlite-attempt-1","expired":false,"size_in_bytes":268435457}`+"\n")
	if err := f.run(t, false); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(f.read(t, "calls"), "/zip") || !strings.Contains(f.read(t, "summary"), "oversized artifact") {
		t.Fatal("oversized artifact was not rejected before download")
	}
}

func TestLedgerRejectsHostileNamesAndFencesOutput(t *testing.T) {
	var stream strings.Builder
	for _, name := range []string{"TestSafe", "TestBad/`$(touch injected)`"} {
		value, err := json.Marshal(map[string]string{"Action": "fail", "Package": "example.com/tr", "Test": name})
		if err != nil {
			t.Fatal(err)
		}
		fmt.Fprintln(&stream, string(value))
	}
	stream.WriteString("{\"Action\":\"output\",\"Package\":\"example.com/tr\",\"Test\":\"TestSafe\",\"Output\":\"````\\n@mention \\u001b[31mtext\\u202e\"}\n")
	f := newLedgerFixture(t, stream.String())
	f.put(t, "run.json", `{"head_sha":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa","head_branch":"$(touch injected)","event":"push","head_repository":{"full_name":"example/repo"}}`)
	if err := f.run(t, false); err != nil {
		t.Fatal(err)
	}
	var request struct{ Body, Title string }
	if err := json.Unmarshal([]byte(f.read(t, "writes.jsonl")), &request); err != nil {
		t.Fatal(err)
	}
	if request.Title != "CI failure: TestSafe in example.com/tr" || !strings.Contains(request.Body, "`````text\n````\n@mention text\n`````\n") || !strings.Contains(request.Body, "not shown: not a plain branch name") {
		t.Fatalf("unsafe request: %+v", request)
	}
	if _, err := os.Stat(filepath.Join(f.dir, "ledger", "injected")); !os.IsNotExist(err) {
		t.Fatalf("hostile input executed: %v", err)
	}
	if !strings.Contains(f.read(t, "summary"), "1 failed tests were skipped") {
		t.Fatal("hostile test name was not rejected")
	}
}

func TestLedgerRecognizesBrowserShardReports(t *testing.T) {
	for _, backend := range []string{"sqlite", "postgres"} {
		for _, shard := range []string{"1", "2"} {
			t.Run(backend+"/"+shard, func(t *testing.T) {
				f := newLedgerFixture(t, mixedRun)
				job := "browser (" + backend + ", shard " + shard + ")"
				f.put(t, "jobs.jsonl", fmt.Sprintf("{\"id\":1,\"name\":%q,\"conclusion\":\"failure\"}\n", job))
				f.put(t, "artifacts.jsonl", fmt.Sprintf("{\"id\":10,\"name\":\"go-test-json-browser-%s-shard-%s-attempt-1\",\"expired\":false,\"size_in_bytes\":100}\n", backend, shard))
				if err := f.run(t, false); err != nil {
					t.Fatal(err)
				}
				if writes := f.read(t, "writes.jsonl"); writes == "" || !strings.Contains(writes, job) {
					t.Fatalf("shard failure missing from ledger: %s", writes)
				}
			})
		}
	}
}

// The nightly soak (soak.yml) names each job and artifact with its run; the ledger reads them as it reads CI's, with
// the job's own artifact, and a scheduled run on main records like a push.
func TestLedgerRecognizesSoakReports(t *testing.T) {
	for _, tc := range []struct{ job, artifact string }{
		{"system (no database, run 1)", "go-test-json-system-none-run-1-attempt-1"},
		{"system (sqlite, run 2)", "go-test-json-system-sqlite-run-2-attempt-1"},
		{"system (postgres, run 3)", "go-test-json-system-postgres-run-3-attempt-1"},
		{"browser (sqlite, shard 1, run 1)", "go-test-json-browser-sqlite-shard-1-run-1-attempt-1"},
		{"browser (postgres, shard 2, run 3)", "go-test-json-browser-postgres-shard-2-run-3-attempt-1"},
	} {
		t.Run(tc.job, func(t *testing.T) {
			f := newLedgerFixture(t, mixedRun)
			f.put(t, "run.json", `{"head_sha":"`+strings.Repeat("a", 40)+`","head_branch":"main","event":"schedule","head_repository":{"full_name":"example/repo"}}`)
			f.put(t, "jobs.jsonl", fmt.Sprintf("{\"id\":1,\"name\":%q,\"conclusion\":\"failure\"}\n", tc.job))
			// The run's other report, under the name without the run, is never read for this job.
			f.put(t, "artifacts.jsonl", fmt.Sprintf("{\"id\":12,\"name\":%q,\"expired\":false,\"size_in_bytes\":100}\n{\"id\":10,\"name\":%q,\"expired\":false,\"size_in_bytes\":100}\n",
				strings.Replace(tc.artifact, "-run-", "-run-9", 1), tc.artifact))
			if err := f.run(t, false); err != nil {
				t.Fatal(err)
			}
			writes := f.read(t, "writes.jsonl")
			if writes == "" || !strings.Contains(writes, tc.job) || !strings.Contains(writes, "| Event | schedule |") || !strings.Contains(writes, "| Branch | `main` |") {
				t.Fatalf("soak failure missing from ledger: %s", writes)
			}
		})
	}
	// Names outside the soak's matrix are not test jobs: no report is read for them.
	for _, job := range []string{"system (sqlite, run 4)", "system (sqlite, run 1, shard 1)", "browser (sqlite, run 1)x"} {
		t.Run(job, func(t *testing.T) {
			f := newLedgerFixture(t, mixedRun)
			f.put(t, "jobs.jsonl", fmt.Sprintf("{\"id\":1,\"name\":%q,\"conclusion\":\"failure\"}\n", job))
			if err := f.run(t, false); err != nil {
				t.Fatal(err)
			}
			if strings.Contains(f.read(t, "calls"), "/zip") || f.read(t, "writes.jsonl") != "" {
				t.Fatalf("%q was read as a test job", job)
			}
		})
	}
}

// The soak's job and artifact names are the ones the ledger reads, it is one of the workflows the ledger follows, and
// it runs system and browser three times on both backends with the browser budgets on.
func TestSoakWorkflowMatchesTheLedger(t *testing.T) {
	read := func(name string) string {
		data, err := os.ReadFile("../../.github/workflows/" + name)
		if err != nil {
			t.Fatal(err)
		}
		return string(data)
	}
	soak, ledger := read("soak.yml"), read("ci-failures.yml")
	for _, want := range []string{
		"name: Soak\n",
		"  schedule:\n    - cron: ",
		"        backend: [no database, sqlite, postgres]\n        run: [1, 2, 3]\n",
		"        backend: [sqlite, postgres]\n        shard: [1, 2]\n        run: [1, 2, 3]\n",
		"    name: system (${{ matrix.backend }}, run ${{ matrix.run }})\n",
		"    name: browser (${{ matrix.backend }}, shard ${{ matrix.shard }}, run ${{ matrix.run }})\n",
		"run: make test-group GROUP=system ",
		"run: make test-browser BROWSER_SHARD=",
		"go-test-json-system-${{ matrix.backend == 'no database' && 'none' || matrix.backend }}-run-${{ matrix.run }}-attempt-${{ github.run_attempt }}",
		"go-test-json-browser-${{ matrix.backend }}-shard-${{ matrix.shard }}-run-${{ matrix.run }}-attempt-${{ github.run_attempt }}",
		"ATC_BROWSER_BUDGET: \"1\"",
	} {
		if !strings.Contains(soak, want) {
			t.Errorf("soak.yml missing %q", want)
		}
	}
	if strings.Contains(read("ci.yml"), "ATC_BROWSER_BUDGET") {
		t.Error("ci.yml turns the browser budgets on; only the soak does")
	}
	if !strings.Contains(ledger, "    workflows: [CI, Soak]\n") || !strings.Contains(ledger, `(,\ run\ [1-3])?`) {
		t.Error("the ledger does not follow the soak")
	}
}

func TestLedgerStressAndInfrastructure(t *testing.T) {
	for _, tc := range []struct{ name, event, branch, job, changed, stream, title string }{
		{"dispatch", "workflow_dispatch", "topic", "stress (sqlite, chunk 0)", "", `{"Package":"./internal/alpha","Name":"TestAlpha","Fail":1}`, "CI failure: TestAlpha in internal/alpha"},
		{"pr unchanged", "pull_request", "topic", "stress (sqlite, chunk 0)", "./internal/alpha\t-\t^(TestBeta)$\n", `{"Package":"./internal/alpha","Name":"TestAlpha","Fail":1}`, "CI failure: TestAlpha in internal/alpha"},
		{"pr changed", "pull_request", "topic", "stress (sqlite, chunk 0)", "./internal/alpha\t-\t^(TestAlpha)$\n", `{"Package":"./internal/alpha","Name":"TestAlpha","Fail":1}`, ""},
		{"pr invalid provenance", "pull_request", "topic", "stress (sqlite, chunk 0)", "bad", `{"Package":"./internal/alpha","Name":"TestAlpha","Fail":1}`, ""},
		{"main infrastructure", "push", "main", "lint", "", "", "CI failure: job lint"},
		{"branch infrastructure", "workflow_dispatch", "topic", "lint", "", "", ""},
		{"main missing report", "push", "main", "unit (sqlite)", "", "", ""},
		{"main aggregate", "push", "main", "tests", "", "", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newLedgerFixture(t, "")
			f.put(t, "run.json", fmt.Sprintf(`{"head_sha":"%s","head_branch":%q,"event":%q,"head_repository":{"full_name":"example/repo"}}`, strings.Repeat("a", 40), tc.branch, tc.event))
			f.put(t, "jobs.jsonl", fmt.Sprintf("{\"id\":1,\"name\":%q,\"conclusion\":\"failure\"}\n", tc.job))
			f.put(t, "artifacts.jsonl", "{\"id\":10,\"name\":\"stress-results-attempt-1-sqlite-0\",\"size_in_bytes\":100,\"expired\":false}\n{\"id\":10,\"name\":\"stress-changed-attempt-1\",\"size_in_bytes\":100,\"expired\":false}\n")
			var archive bytes.Buffer
			zw := zip.NewWriter(&archive)
			for name, data := range map[string]string{"results-sqlite-0.jsonl": tc.stream, "stress-changed": tc.changed} {
				w, err := zw.Create(name)
				if err != nil {
					t.Fatal(err)
				}
				if _, err := w.Write([]byte(data)); err != nil {
					t.Fatal(err)
				}
			}
			if err := zw.Close(); err != nil {
				t.Fatal(err)
			}
			writeFixture(t, filepath.Join(f.dir, "artifact.zip"), archive.Bytes())
			if err := f.run(t, false); err != nil {
				t.Fatal(err)
			}
			writes := f.read(t, "writes.jsonl")
			if tc.title == "" {
				if writes != "" {
					t.Fatalf("unexpected issue: %s", writes)
				}
				return
			}
			var request struct{ Title, Body string }
			if err := json.Unmarshal([]byte(writes), &request); err != nil {
				t.Fatal(err)
			}
			if request.Title != tc.title {
				t.Fatalf("got %q want %q", request.Title, tc.title)
			}
			if strings.HasPrefix(tc.title, "CI failure: job ") {
				for _, want := range []string{"Job `lint` failed in run 123 without a failed test report.", "| Conclusion | failure |", "| Attempt | 1 |", "/job/1"} {
					if !strings.Contains(request.Body, want) {
						t.Fatalf("job body missing %q: %s", want, request.Body)
					}
				}
				if strings.Contains(request.Body, "| Package |") || strings.Contains(request.Body, "failure of the test") {
					t.Fatal("job described as test")
				}
			}
		})
	}
}

func TestLedgerMainJobDedupesWhileOpen(t *testing.T) {
	f := newLedgerFixture(t, "")
	f.put(t, "run.json", `{"head_sha":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa","head_branch":"main","event":"push","head_repository":{"full_name":"example/repo"}}`)
	f.put(t, "jobs.jsonl", "{\"id\":1,\"name\":\"lint\",\"conclusion\":\"failure\"}\n")
	f.put(t, "open.jsonl", "{\"number\":41,\"title\":\"CI failure: job lint\"}\n")
	if err := f.run(t, false); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(f.read(t, "calls"), "/issues/41/comments") || !strings.Contains(f.read(t, "writes.jsonl"), "It failed again.") {
		t.Fatal("existing job issue was not updated")
	}
}

// zipReport streams archive members through the workflow's actual report reader.
func (f ledgerFixture) zipReport(t *testing.T, members map[string]string) {
	t.Helper()
	var archive bytes.Buffer
	zw := zip.NewWriter(&archive)
	for name, data := range members {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write([]byte(data)); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	writeFixture(t, filepath.Join(f.dir, "artifact.zip"), archive.Bytes())
}

func TestLedgerAttemptAndCancellation(t *testing.T) {
	for _, tc := range []struct {
		name, runConclusion, jobAttempt, started, jobConclusion string
		missing                                                 bool
	}{
		{"carried attempt", "failure", "1", "2026-01-02T00:00:00Z", "failure", false},
		{"carried start", "failure", "2", "2026-01-01T00:00:00Z", "failure", false},
		{"missing report", "failure", "2", "2026-01-02T00:00:00Z", "failure", true},
		{"cancelled run", "cancelled", "2", "2026-01-02T00:00:00Z", "failure", false},
		{"cancelled job", "failure", "2", "2026-01-02T00:00:00Z", "cancelled", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newLedgerFixture(t, "")
			f.attempt = "2"
			f.put(t, "run.json", fmt.Sprintf(`{"head_sha":"%s","head_branch":"main","event":"push","conclusion":%q,"run_started_at":"2026-01-02T00:00:00Z","head_repository":{"full_name":"example/repo"}}`, strings.Repeat("a", 40), tc.runConclusion))
			f.put(t, "jobs.jsonl", fmt.Sprintf(`{"id":1,"name":"unit (sqlite)","conclusion":%q,"run_attempt":%s,"started_at":%q}`, tc.jobConclusion, tc.jobAttempt, tc.started))
			if !tc.missing {
				f.put(t, "artifacts.jsonl", `{"id":10,"name":"go-test-json-unit-sqlite-attempt-2","size_in_bytes":100,"expired":false}`)
			}
			if err := f.run(t, false); err != nil {
				t.Fatal(err)
			}
			if got := f.read(t, "writes.jsonl"); got != "" {
				t.Fatalf("unexpected carried or cancelled issue: %s", got)
			}
		})
	}
}

func TestLedgerStressRerunProvenance(t *testing.T) {
	for _, tc := range []struct {
		name, artifacts, changed string
		want                     bool
	}{
		{"earlier selection", "1", "./internal/alpha\t-\t^(TestBeta)$\n", true},
		{"newest selection", "1,2,4", "./internal/alpha\t-\t^(TestAlpha)$\n", false},
		{"missing selection", "", "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newLedgerFixture(t, "")
			f.attempt = "3"
			f.put(t, "jobs.jsonl", `{"id":1,"name":"stress (sqlite, chunk 0)","conclusion":"failure","run_attempt":3}`)
			artifacts := `{"id":10,"name":"stress-results-attempt-3-sqlite-0","size_in_bytes":100,"expired":false}` + "\n"
			for _, n := range strings.Split(tc.artifacts, ",") {
				if n != "" {
					id := 12
					if tc.name == "earlier selection" || n == "2" {
						id = 11
					}
					artifacts += fmt.Sprintf("{\"id\":%d,\"name\":\"stress-changed-attempt-%s\",\"size_in_bytes\":100,\"expired\":false}\n", id, n)
				}
			}
			f.put(t, "artifacts.jsonl", artifacts)
			f.zipReport(t, map[string]string{"stress-changed": tc.changed})
			if err := os.Rename(filepath.Join(f.dir, "artifact.zip"), filepath.Join(f.dir, "selection.zip")); err != nil {
				t.Fatal(err)
			}
			f.zipReport(t, map[string]string{"stress-changed": tc.changed, "results-sqlite-0.jsonl": `{"Package":"./internal/alpha","Name":"TestAlpha","Fail":1}`})
			if err := f.run(t, false); err != nil {
				t.Fatal(err)
			}
			if got := f.read(t, "writes.jsonl") != ""; got != tc.want {
				t.Fatalf("writes=%s", f.read(t, "writes.jsonl"))
			}
			if tc.name == "newest selection" && !strings.Contains(f.read(t, "ledger/changed.tsv"), "TestAlpha") {
				t.Fatal("selection not read")
			}
			if tc.name == "missing selection" && !strings.Contains(f.read(t, "summary"), "provenance unavailable") {
				t.Fatal("missing summary")
			}
		})
	}
}

func TestLedgerHostileStressAndRootDedupe(t *testing.T) {
	f := newLedgerFixture(t, "")
	f.put(t, "run.json", `{"head_sha":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa","head_branch":"topic","event":"workflow_dispatch","head_repository":{"full_name":"example/repo"}}`)
	f.put(t, "jobs.jsonl", "{\"id\":1,\"name\":\"stress (sqlite, chunk 0)\",\"conclusion\":\"failure\"}\n{\"id\":2,\"name\":\"unit (sqlite)\",\"conclusion\":\"failure\"}\n")
	f.put(t, "artifacts.jsonl", "{\"id\":10,\"name\":\"stress-results-attempt-1-sqlite-0\",\"size_in_bytes\":100,\"expired\":false}\n{\"id\":10,\"name\":\"go-test-json-unit-sqlite-attempt-1\",\"size_in_bytes\":100,\"expired\":false}\n")
	var stream strings.Builder
	for _, name := range []string{"Test@alpha", "Test`alpha", "TestAlpha\n::add-mask::hidden", strings.Repeat("A", 20000), "Test$(touch injected)"} {
		b, err := json.Marshal(map[string]any{"Package": "./internal/alpha", "Name": name, "Fail": 1})
		if err != nil {
			t.Fatal(err)
		}
		stream.Write(b)
		stream.WriteByte('\n')
	}
	stream.WriteString("::stop-commands::alpha\n" + strings.Repeat("[", 20000) + "\n")
	stream.WriteString(`{"Package":"./../../etc","Name":"TestTraversal","Fail":1}` + "\n")
	stream.WriteString(`{"Package":"./.","Name":"TestAlpha","Fail":1,"Output":"@alpha ::add-mask::secret"}` + "\n")
	f.zipReport(t, map[string]string{"results-sqlite-0.jsonl": stream.String(), "go-test.json": "{\"Action\":\"fail\",\"Package\":\"github.com/example/repo\",\"Test\":\"TestAlpha\"}\n"})
	if err := f.run(t, false); err != nil {
		t.Fatal(err)
	}
	writes := f.read(t, "writes.jsonl")
	var request struct{ Title, Body string }
	if err := json.Unmarshal([]byte(writes), &request); err != nil {
		t.Fatal(err)
	}
	if request.Title != "CI failure: TestAlpha in github.com/example/repo" {
		t.Fatalf("root did not dedupe: %s", writes)
	}
	for _, hostile := range []string{"@alpha", "::", "Traversal", "injected"} {
		if strings.Contains(writes, hostile) {
			t.Fatalf("hostile data escaped: %s", hostile)
		}
	}
	if _, err := os.Stat(filepath.Join(f.dir, "ledger", "injected")); !os.IsNotExist(err) {
		t.Fatal("shell injection")
	}
}

func TestLedgerAggregateDoesNotDuplicateTestFailure(t *testing.T) {
	f := newLedgerFixture(t, "{\"Action\":\"fail\",\"Package\":\"example.com/alpha\",\"Test\":\"TestAlpha\"}\n")
	f.put(t, "run.json", `{"head_sha":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa","head_branch":"main","event":"push","head_repository":{"full_name":"example/repo"}}`)
	f.put(t, "jobs.jsonl", "{\"id\":1,\"name\":\"unit (sqlite)\",\"conclusion\":\"failure\"}\n{\"id\":2,\"name\":\"tests\",\"conclusion\":\"failure\"}\n")
	if err := f.run(t, false); err != nil {
		t.Fatal(err)
	}
	var request struct{ Title string }
	if err := json.Unmarshal([]byte(f.read(t, "writes.jsonl")), &request); err != nil {
		t.Fatal(err)
	}
	if request.Title != "CI failure: TestAlpha in example.com/alpha" {
		t.Fatal(request.Title)
	}
}

// One hang is one failure (CI10): a package that timed out with several tests running opens one issue, titled by the
// valid test the panic lists first (Go sorts by name), with every running test and its duration in the body. A test that
// failed on its own keeps its own issue, and a failed build is still the package.
func TestLedgerOneIssuePerHang(t *testing.T) {
	type request struct{ Title, Body string }
	issues := func(t *testing.T, f ledgerFixture) []request {
		t.Helper()
		var out []request
		for _, line := range strings.Split(strings.TrimSpace(f.read(t, "writes.jsonl")), "\n") {
			var r request
			if err := json.Unmarshal([]byte(line), &r); err != nil {
				t.Fatal(err)
			}
			out = append(out, r)
		}
		return out
	}
	t.Run("captured stream", func(t *testing.T) {
		stream, err := os.ReadFile(filepath.Join("testdata", "parallel-timeout.jsonl"))
		if err != nil {
			t.Fatal(err)
		}
		f := newLedgerFixture(t, string(stream))
		if err := f.run(t, false); err != nil {
			t.Fatal(err)
		}
		got := issues(t, f)
		if len(got) != 2 {
			t.Fatalf("want one issue for the failed test and one for the hang, got %d: %+v", len(got), got)
		}
		titles := []string{got[0].Title, got[1].Title}
		if titles[0] != "CI failure: TestFails in example.com/tr" || titles[1] != "CI failure: TestHangA in example.com/tr" {
			t.Fatalf("wrong titles: %q", titles)
		}
		for _, want := range []string{"| Running when the package failed | `TestHangA` (1s)<br>`TestHangB` (1s) |", "| Test | `TestHangA` |"} {
			if !strings.Contains(got[1].Body, want) {
				t.Fatalf("hang body lacks %q:\n%s", want, got[1].Body)
			}
		}
		if strings.Contains(got[0].Body, "Running when the package failed") {
			t.Fatalf("a failed test's issue lists the hang:\n%s", got[0].Body)
		}
	})
	// The stable title follows the list by name; the body follows durations.
	t.Run("stable title and duration ordered body", func(t *testing.T) {
		stream := strings.Join([]string{
			`{"Action":"run","Package":"example.com/tr","Test":"TestAShort"}`,
			`{"Action":"run","Package":"example.com/tr","Test":"TestZLong"}`,
			`{"Action":"output","Package":"example.com/tr","Test":"TestAShort","Output":"\trunning tests:\n"}`,
			`{"Action":"output","Package":"example.com/tr","Test":"TestAShort","Output":"\t\tTestAShort (1s)\n"}`,
			`{"Action":"output","Package":"example.com/tr","Test":"TestAShort","Output":"\t\tTestZLong (9m59s)\n"}`,
			`{"Action":"fail","Package":"example.com/tr"}`,
		}, "\n")
		f := newLedgerFixture(t, stream)
		if err := f.run(t, false); err != nil {
			t.Fatal(err)
		}
		got := issues(t, f)
		if len(got) != 1 || got[0].Title != "CI failure: TestAShort in example.com/tr" || !strings.Contains(got[0].Body, "`TestZLong` (9m59s)<br>`TestAShort` (1s)") {
			t.Fatalf("wrong hang issue: %+v", got)
		}
	})
	for _, tc := range []struct{ name, names, list, title, row string }{
		{"invalid member", "TestA,TestB,TestB/user@example", "", "TestA", "`TestA`"},
		{"invalid listed title", "TestA/user@example,TestZ", "TestA/user@example,TestZ", "TestZ", "`TestZ` (1s)"},
		{"invalid and multiple valid", "TestA/user@example,TestY,TestZ", "TestA/user@example", "(timeout)", "`TestY`<br>`TestZ`"},
		{"only invalid", "TestA/user@example", "TestA/user@example", "(timeout)", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var stream strings.Builder
			for _, name := range strings.Split(tc.names, ",") {
				fmt.Fprintf(&stream, "{\"Action\":\"run\",\"Package\":\"example.com/tr\",\"Test\":%q}\n", name)
			}
			if tc.list != "" {
				stream.WriteString(`{"Action":"output","Package":"example.com/tr","Test":"TestA/user@example","Output":"\trunning tests:\n"}` + "\n")
				for _, name := range strings.Split(tc.list, ",") {
					fmt.Fprintf(&stream, "{\"Action\":\"output\",\"Package\":\"example.com/tr\",\"Test\":\"TestA/user@example\",\"Output\":%q}\n", "\t\t"+name+" (1s)\n")
				}
			}
			stream.WriteString(`{"Action":"fail","Package":"example.com/tr"}` + "\n")
			f := newLedgerFixture(t, stream.String())
			if err := f.run(t, false); err != nil {
				t.Fatal(err)
			}
			got := issues(t, f)
			if len(got) != 1 || got[0].Title != "CI failure: "+tc.title+" in example.com/tr" || !strings.Contains(got[0].Body, tc.row) {
				t.Fatalf("wrong hang issue: %+v", got)
			}
			if strings.Contains(f.read(t, "writes.jsonl")+f.read(t, "summary"), "user@example") {
				t.Fatal("invalid name escaped")
			}
			if !strings.Contains(f.read(t, "summary"), "1 running test names were omitted") {
				t.Fatal("missing dropped-name count")
			}
		})
	}
	// Several tests running and no list to name one: the hang is "(timeout)", with all of them in the body.
	t.Run("no list", func(t *testing.T) {
		stream := strings.Join([]string{
			`{"Action":"run","Package":"example.com/tr","Test":"TestA"}`,
			`{"Action":"run","Package":"example.com/tr","Test":"TestB"}`,
			`{"Action":"fail","Package":"example.com/tr"}`,
		}, "\n")
		f := newLedgerFixture(t, stream)
		if err := f.run(t, false); err != nil {
			t.Fatal(err)
		}
		got := issues(t, f)
		if len(got) != 1 || got[0].Title != "CI failure: (timeout) in example.com/tr" || !strings.Contains(got[0].Body, "`TestA`<br>`TestB`") {
			t.Fatalf("wrong hang issue: %+v", got)
		}
		// The same hang the next night comments on the same issue.
		f.put(t, "open.jsonl", `{"number":7,"title":"CI failure: (timeout) in example.com/tr"}`+"\n")
		if err := f.run(t, false); err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(f.read(t, "calls"), "issues/7/comments") {
			t.Fatalf("the repeated hang did not comment on its issue: %s", f.read(t, "calls"))
		}
	})
	// A hostile name in the list is neither a title nor in a body; a failed build is still the package.
	t.Run("hostile list and failed build", func(t *testing.T) {
		stream := strings.Join([]string{
			`{"Action":"run","Package":"example.com/tr","Test":"TestA"}`,
			`{"Action":"output","Package":"example.com/tr","Test":"TestA","Output":"\trunning tests:\n"}`,
			"{\"Action\":\"output\",\"Package\":\"example.com/tr\",\"Test\":\"TestA\",\"Output\":\"\\t\\tTestA (1s)\\n\"}",
			`{"Action":"output","Package":"example.com/tr","Test":"TestA","Output":"\t\t@evil|x (1s)\n"}`,
			`{"Action":"fail","Package":"example.com/tr"}`,
			`{"Action":"fail","Package":"example.com/build"}`,
		}, "\n")
		f := newLedgerFixture(t, stream)
		if err := f.run(t, false); err != nil {
			t.Fatal(err)
		}
		got := issues(t, f)
		if len(got) != 2 || got[0].Title != "CI failure: (package) in example.com/build" || got[1].Title != "CI failure: TestA in example.com/tr" {
			t.Fatalf("wrong issues: %+v", got)
		}
		if row, _, _ := strings.Cut(strings.SplitN(got[1].Body, "Running when the package failed | ", 2)[1], "\n"); strings.Contains(row, "evil") {
			t.Fatalf("a name outside the running tests reached the table: %s", row)
		}
	})
}
