package terminal_test

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/bkuberek/codeatc/internal/protocol"
)

// an exit report carries the last 40 lines of a dead pane, redacted (security.md, "Secrets in data"). A PEM
// private key longer than the window, which is every RSA key of 2048 bits or more, loses its BEGIN line to the
// window, and the redactor only knows a block by its BEGIN line: the key's body and END line reach the report.
func TestAPrivateKeyWhoseBeginLineScrolledOutIsStillRedacted(t *testing.T) {
	r := newRig(t, fastStart(), func(o *rigOptions) { o.timing.ReapEvery = 100 * time.Millisecond })
	rp := r.newRepo("demo")
	item := r.launchItem(rp)
	r.launched(item)
	r.waitStartWatch(item)

	ctx := context.Background()
	name := session(item.LaneID)
	typeLine := func(line string) {
		if err := r.console.Type(ctx, name, line); err != nil {
			t.Fatal(err)
		}
		if err := r.console.Keys(ctx, name, "Enter"); err != nil {
			t.Fatal(err)
		}
	}
	// A fake key, built from parts: 26 lines of 64 base64 characters, as `cat id_rsa` prints a 2048-bit key.
	body := make([]string, 26)
	for i := range body {
		body[i] = fmt.Sprintf("Q6FAKEKEYMATERIAL%02d", i) + strings.Repeat("Ab3+", 11) + "Ab3"
	}
	// Each line waits for the program's echo of it, so the pane holds the key as `cat` prints it, one line after
	// the other: the terminal's echo of the next typed line cannot land in the middle of the program's output.
	typeAndWait := func(line string) {
		typeLine(line)
		waitFor(t, "the echo of a key line", func() bool { return r.screenHas(name, "echo: "+line) })
	}
	typeAndWait("-----BEGIN RSA " + "PRIVATE KEY-----")
	for _, line := range body {
		typeAndWait(line)
	}
	typeAndWait("-----END RSA " + "PRIVATE KEY-----")
	typeLine("quit")

	exited := decode[protocol.ProcessExited](t, r.waitEvent(protocol.EventSessionProcessExited, 1))
	for _, line := range body {
		if strings.Contains(exited.ScreenTail, line) {
			t.Errorf("the exit report carries a line of the private key: %q", line)
		}
	}
	if t.Failed() {
		t.Logf("screen_tail as journaled:\n%s", exited.ScreenTail)
	}
}
