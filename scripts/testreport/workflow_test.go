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
  */attempts/1) cat "$FIXTURE/run.json" ;;
  */jobs\?*) cat "$FIXTURE/jobs.jsonl" ;;
  */artifacts\?*) cat "$FIXTURE/artifacts.jsonl" ;;
  */artifacts/10/zip) cat "$FIXTURE/artifact.zip" ;;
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
	cmd.Env = append(os.Environ(), "PATH="+f.dir+string(os.PathListSeparator)+os.Getenv("PATH"), "GH_TOKEN=", "REPO=example/repo", "RUN_ID=123", "RUN_ATTEMPT=1", "RUNNER_TEMP="+f.dir, "GITHUB_STEP_SUMMARY="+filepath.Join(f.dir, "summary"), "FIXTURE="+f.dir, "FAIL_WRITE="+fail)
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

func TestLedgerStressAndInfrastructure(t *testing.T) {
	for _, tc := range []struct{ name, event, branch, job, changed, stream, title string }{
		{"dispatch", "workflow_dispatch", "topic", "stress (sqlite, chunk 0)", "", `{"Package":"./internal/alpha","Name":"TestAlpha","Fail":1}`, "CI failure: TestAlpha in internal/alpha"},
		{"push", "push", "main", "stress (sqlite, chunk 0)", "", `{"Package":"./internal/alpha","Name":"TestAlpha","Fail":1}`, "CI failure: TestAlpha in internal/alpha"},
		{"pr unchanged", "pull_request", "topic", "stress (sqlite, chunk 0)", "./internal/alpha\t-\t^(TestBeta)$\n", `{"Package":"./internal/alpha","Name":"TestAlpha","Fail":1}`, "CI failure: TestAlpha in internal/alpha"},
		{"pr changed", "pull_request", "topic", "stress (sqlite, chunk 0)", "./internal/alpha\t-\t^(TestAlpha)$\n", `{"Package":"./internal/alpha","Name":"TestAlpha","Fail":1}`, ""},
		{"pr invalid provenance", "pull_request", "topic", "stress (sqlite, chunk 0)", "bad", `{"Package":"./internal/alpha","Name":"TestAlpha","Fail":1}`, ""},
		{"main infrastructure", "push", "main", "lint", "", "", "CI failure: job lint"},
		{"branch infrastructure", "workflow_dispatch", "topic", "lint", "", "", ""},
		{"main empty report", "push", "main", "unit (sqlite)", "", "", "CI failure: job unit (sqlite)"},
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
			var request struct{ Title string }
			if err := json.Unmarshal([]byte(writes), &request); err != nil {
				t.Fatal(err)
			}
			if request.Title != tc.title {
				t.Fatalf("got %q want %q", request.Title, tc.title)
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
