package scripts_test

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

var formulaPlatforms = []string{"darwin_arm64", "darwin_amd64", "linux_arm64", "linux_amd64"}

// writeChecksums writes a checksums.txt that lists one archive per platform, the sha256 of each being the platform's
// index repeated, and returns its path.
func writeChecksums(t *testing.T, version string, platforms []string) string {
	t.Helper()
	var b strings.Builder
	for i, p := range platforms {
		fmt.Fprintf(&b, "%s  codeatc_%s_%s.tar.gz\n", strings.Repeat(fmt.Sprint(i+1), 64), version, p)
	}
	path := filepath.Join(t.TempDir(), "checksums.txt")
	if err := os.WriteFile(path, []byte(b.String()), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

func renderFormula(t *testing.T, checksums string) (string, string, error) {
	t.Helper()
	out := filepath.Join(t.TempDir(), "homebrew", "codeatc.rb")
	msg, err := exec.Command("sh", "homebrew-formula.sh", checksums, out).CombinedOutput()
	body, _ := os.ReadFile(out)
	return string(body), string(msg), err
}

func TestHomebrewFormulaScriptFillsTheTemplate(t *testing.T) {
	body, msg, err := renderFormula(t, writeChecksums(t, "1.2.3", formulaPlatforms))
	if err != nil {
		t.Fatalf("homebrew-formula.sh: %v\n%s", err, msg)
	}
	if !strings.Contains(body, "\n  version \"1.2.3\"\n") {
		t.Errorf("the formula does not name version 1.2.3:\n%s", body)
	}
	if strings.Contains(body, "REPLACE_WITH_SHA256_DARWIN") || strings.Contains(body, `sha256 "REPLACE_WITH`) {
		t.Errorf("the formula still holds a placeholder:\n%s", body)
	}
	for i, p := range formulaPlatforms {
		url := regexp.QuoteMeta("codeatc_#{version}_"+p+".tar.gz") + `"\n\s+sha256 "` + strings.Repeat(fmt.Sprint(i+1), 64) + `"`
		if !regexp.MustCompile(url).MatchString(body) {
			t.Errorf("the formula does not pair the %s archive with its sha256:\n%s", p, body)
		}
	}
}

func TestHomebrewFormulaScriptRefusesBadChecksums(t *testing.T) {
	cases := map[string]string{
		"a missing platform": writeChecksums(t, "1.2.3", formulaPlatforms[:3]),
		"no file":            filepath.Join(t.TempDir(), "absent.txt"),
	}
	mixed := filepath.Join(t.TempDir(), "mixed.txt")
	body, err := os.ReadFile(writeChecksums(t, "1.2.3", formulaPlatforms))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(mixed, []byte(strings.Replace(string(body), "1.2.3_linux_amd64", "1.2.4_linux_amd64", 1)), 0o644); err != nil {
		t.Fatal(err)
	}
	cases["two versions"] = mixed
	short := filepath.Join(t.TempDir(), "short.txt")
	if err := os.WriteFile(short, []byte(regexp.MustCompile(`(?m)^1{64}`).ReplaceAllString(string(body), "abc")), 0o644); err != nil {
		t.Fatal(err)
	}
	cases["a short sha256"] = short
	for name, checksums := range cases {
		out, msg, err := renderFormula(t, checksums)
		if err == nil {
			t.Errorf("%s: homebrew-formula.sh succeeded:\n%s", name, out)
		} else if !strings.Contains(msg, "homebrew-formula:") {
			t.Errorf("%s: no message from the script: %s", name, msg)
		}
	}
}
