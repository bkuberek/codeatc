package web

import (
	"crypto/sha256"
	"encoding/hex"
	"io/fs"
	"os/exec"
	"strings"
	"testing"
)

// TestVendoredUPlotMatchesItsChecksums checks the vendored uPlot release against SHA256SUMS. It skips while the
// release is not vendored (vendor/uplot/dist/README.md says why and how).
func TestVendoredUPlotMatchesItsChecksums(t *testing.T) {
	sums, err := fs.ReadFile(UPlot, "vendor/uplot/dist/SHA256SUMS")
	if err != nil {
		t.Skip("uPlot is not vendored yet: run scripts/vendor-uplot.sh on a machine with network access")
	}
	lines := strings.Split(strings.TrimSpace(string(sums)), "\n")
	if len(lines) != 3 {
		t.Fatalf("SHA256SUMS lists %d files, want uPlot.iife.min.js, uPlot.min.css and LICENSE", len(lines))
	}
	for _, line := range lines {
		fields := strings.Fields(line)
		if len(fields) != 2 {
			t.Fatalf("bad line %q", line)
		}
		body, err := fs.ReadFile(UPlot, "vendor/uplot/dist/"+strings.TrimPrefix(fields[1], "*"))
		if err != nil {
			t.Fatal(err)
		}
		sum := sha256.Sum256(body)
		if hex.EncodeToString(sum[:]) != fields[0] {
			t.Errorf("%s does not match its checksum", fields[1])
		}
	}
	license, _ := fs.ReadFile(UPlot, "vendor/uplot/dist/LICENSE")
	if !strings.Contains(string(license), "MIT") {
		t.Error("the license file is not the MIT license")
	}
}

// TestVendoredXTermMatchesItsChecksums checks the vendored xterm.js release against SHA256SUMS.
func TestVendoredXTermMatchesItsChecksums(t *testing.T) {
	sums, err := fs.ReadFile(XTerm, "vendor/xterm/dist/SHA256SUMS")
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(string(sums)), "\n")
	if len(lines) != 5 {
		t.Fatalf("SHA256SUMS lists %d files, want xterm.js, xterm.css, addon-fit.js, addon-webgl.js and LICENSE", len(lines))
	}
	for _, line := range lines {
		fields := strings.Fields(line)
		if len(fields) != 2 {
			t.Fatalf("bad line %q", line)
		}
		body, err := fs.ReadFile(XTerm, "vendor/xterm/dist/"+strings.TrimPrefix(fields[1], "*"))
		if err != nil {
			t.Fatal(err)
		}
		sum := sha256.Sum256(body)
		if hex.EncodeToString(sum[:]) != fields[0] {
			t.Errorf("%s does not match its checksum", fields[1])
		}
	}
}

// TestUsageScriptsPassTheirNodeTests runs the tests of the pure functions of the chart scripts and of the UI, when
// node is there.
func TestUsageScriptsPassTheirNodeTests(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node is not installed")
	}
	out, err := exec.Command(node, "--test", "usage/data.test.js", "app/util.test.js", "app/place.test.js", "app/termsize.test.js", "app/termfiles.test.js", "app/termcompose.test.js").CombinedOutput()
	if err != nil {
		t.Fatalf("node --test failed: %v\n%s", err, out)
	}
}
