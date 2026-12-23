package actor

import (
	"bytes"
	"os"
	"path/filepath"
	"regexp"
	"testing"
)

func TestAThreadIsAVersion4UUIDOfItsLane(t *testing.T) {
	uuid := regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$`)
	a, b := ThreadOf("01MAGBHDDZ6AE7TZ6Z4D2M00SZ"), ThreadOf("01MAGBHDE22T5X5YPSG5PRMVCT")
	if !uuid.MatchString(a) || !uuid.MatchString(b) || a == b || a != ThreadOf("01MAGBHDDZ6AE7TZ6Z4D2M00SZ") {
		t.Fatalf("threads %s and %s", a, b)
	}
}

func TestNoActorTakesAnAgentsName(t *testing.T) {
	for _, name := range []string{"claude", "codex", "bd", "/usr/bin/claude", "atc-tower"} {
		if Is(name) {
			t.Errorf("%s is taken for an actor", name)
		}
	}
	for _, name := range Names {
		if !Is(filepath.Join("/tmp/bin", name)) {
			t.Errorf("%s is not an actor", name)
		}
	}
}

func TestTheBeadsActorOnlyReads(t *testing.T) {
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, ".beads"), 0o755); err != nil {
		t.Fatal(err)
	}
	issues := `[{"id":"x-1","status":"open"},{"id":"x-2","status":"open","dependencies":[{"depends_on_id":"x-1","type":"blocks"}]},{"id":"x-3","status":"closed","closed_at":"2026-12-20T00:00:00Z"}]`
	if err := os.WriteFile(filepath.Join(dir, IssuesFile), []byte(issues), 0o600); err != nil {
		t.Fatal(err)
	}
	var out, errOut bytes.Buffer
	if code := bdMain([]string{"--readonly", "--json", "-C", dir, "update", "x-1", "--claim"}, &out, &errOut); code == 0 {
		t.Error("bd took a write")
	}
	out.Reset()
	if code := bdMain([]string{"--readonly", "--json", "-C", dir, "ready"}, &out, &errOut); code != 0 || !bytes.Contains(out.Bytes(), []byte(`"x-1"`)) || bytes.Contains(out.Bytes(), []byte(`"x-2"`)) {
		t.Errorf("ready answered %s", out.String())
	}
	out.Reset()
	if code := bdMain([]string{"--readonly", "--json", "-C", dir, "list", "--status", "closed", "--closed-after", "2026-12-01"}, &out, &errOut); code != 0 || !bytes.Contains(out.Bytes(), []byte(`"x-3"`)) {
		t.Errorf("list of closed answered %s", out.String())
	}
}
