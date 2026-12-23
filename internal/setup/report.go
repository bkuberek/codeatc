package setup

import (
	"errors"
	"fmt"
	"io"

	"github.com/bkuberek/codeatc/deploy"
)

// Says is the outcome in a sentence about the service.
func (o Outcome) Says(service string) string {
	switch o {
	case Started:
		return service + " was started"
	case Restarted:
		return service + " was restarted"
	}
	return service + " runs"
}

// Report is what a teardown says as it goes: each thing it did on standard output, each failure on standard error.
// A failure does not end the teardown; it makes it exit with status 1 when it is done.
type Report struct {
	stdout, stderr io.Writer
	prefix         string
	did, failed    bool
	foreign        bool
}

// NewReport starts a report; prefix starts each error line ("atc-tower: teardown").
func NewReport(stdout, stderr io.Writer, prefix string) *Report {
	return &Report{stdout: stdout, stderr: stderr, prefix: prefix}
}

// Did says what was done.
func (r *Report) Did(format string, args ...any) {
	r.did = true
	_, _ = fmt.Fprintf(r.stdout, format+"\n", args...)
}

// Check reports err, when there is one, and says whether there was none.
func (r *Report) Check(err error) bool {
	if err == nil {
		return true
	}
	r.failed = true
	_, _ = fmt.Fprintf(r.stderr, "%s: %v\n", r.prefix, err)
	return false
}

// CheckUninstall reports the error of Host.Uninstall, and says whether the teardown may go on with what the service
// used. A unit that is not setup's stays: the teardown goes on, but leaves alone what the service it left may use.
func (r *Report) CheckUninstall(err error) (goOn bool) {
	var e *Error
	if errors.As(err, &e) && e.notOurs {
		r.Check(err)
		r.foreign = true
		return true
	}
	return r.Check(err)
}

// Foreign says whether a unit that is not setup's was left in place.
func (r *Report) Foreign() bool { return r.foreign }

// Remove removes a file and says so.
func (r *Report) Remove(path string) {
	if removed, err := RemoveFile(path); r.Check(err) && removed {
		r.Did("removed %s", path)
	}
}

// RemoveGlob removes the files a pattern matches and says so.
func (r *Report) RemoveGlob(pattern string) {
	if n, err := RemoveGlob(pattern); r.Check(err) && n > 0 {
		r.Did("removed %s (%d)", pattern, n)
	}
}

// RemoveTree removes what RemoveTree does and says so, and names what it kept.
func (r *Report) RemoveTree(dir string, depth int) {
	kept, err := RemoveTree(dir, depth)
	if !r.Check(err) {
		return
	}
	for _, path := range kept {
		r.Did("kept %s, which setup did not expect there", path)
	}
}

// RemoveDir removes a directory when it is empty and says so.
func (r *Report) RemoveDir(dir string) {
	if removed, err := RemoveDirIfEmpty(dir); r.Check(err) && removed {
		r.Did("removed %s", dir)
	}
}

// RemoveOwned removes a file of the service's setup; one that is not setup's stays, which is a failure.
func (r *Report) RemoveOwned(path string, s deploy.Service) {
	exists, owned, err := Owned(path, s.Marker())
	switch {
	case !r.Check(err), !exists:
	case !owned:
		r.Check(NotOurs(path, s.Writer))
	default:
		r.Remove(path)
	}
}

// Finish says nothing when nothing was there to do, and returns the exit status.
func (r *Report) Finish(nothing string) int {
	if !r.did && !r.failed {
		_, _ = fmt.Fprintln(r.stdout, nothing)
	}
	if r.failed {
		return ExitFailure
	}
	return ExitOK
}
