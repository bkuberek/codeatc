package attachpath_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/bkuberek/codeatc/internal/daemon/attachpath"
	"github.com/bkuberek/codeatc/internal/testos"
)

// placeHome is a home with ~/.ssh and ~/development, its links resolved.
func placeHome(t *testing.T) string {
	t.Helper()
	home, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for _, dir := range []string{".ssh", "development"} {
		if err := os.MkdirAll(filepath.Join(home, dir), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	return home
}

// terminal.md, "Launch options", Where the paths may point: a refused place is refused by what it is, so a name the
// spelling check does not know (here a link, which atcd resolves first anyway) is refused too.
func TestPlaceRefusalComparesDirectoriesByIdentity(t *testing.T) {
	home := placeHome(t)
	other := t.TempDir()
	link := filepath.Join(other, "keys")
	if err := os.Symlink(filepath.Join(home, ".ssh"), link); err != nil {
		t.Fatal(err)
	}
	for _, dir := range []string{
		home,
		filepath.Join(home, ".ssh"),
		link,
		filepath.Join(link, "inner"),
		filepath.Join(link, "not", "made", "yet"),
	} {
		if why := attachpath.PlaceRefusal(dir, home); why == "" {
			t.Errorf("PlaceRefusal(%s) = not refused", dir)
		}
	}
	for _, dir := range []string{filepath.Join(home, "development"), filepath.Join(home, "development", "gone"), other} {
		if why := attachpath.PlaceRefusal(dir, home); why != "" {
			t.Errorf("PlaceRefusal(%s) = %q, want not refused", dir, why)
		}
	}
	if why := attachpath.PlaceRefusal(filepath.Join(home, ".ssh"), ""); why != "" {
		t.Errorf("PlaceRefusal without a home = %q", why)
	}
}

// On macOS /System/Volumes/Data/<path> is /<path>, a firmlink EvalSymlinks leaves alone.
func TestPlaceRefusalRefusesTheDataVolumeSpelling(t *testing.T) {
	testos.Only(t, "darwin")
	home := placeHome(t)
	given := filepath.Join("/System/Volumes/Data", home, ".ssh")
	if resolved, err := filepath.EvalSymlinks(given); err != nil || resolved != given {
		t.Skipf("the Data volume spelling resolves to %q here: %v", resolved, err)
	}
	if !sameDir(t, given, filepath.Join(home, ".ssh")) {
		t.Skip("no Data volume alias here")
	}
	for _, dir := range []string{given, filepath.Join(given, "not", "made"), filepath.Join("/System/Volumes/Data", home)} {
		if why := attachpath.PlaceRefusal(dir, home); why == "" {
			t.Errorf("PlaceRefusal(%s) = not refused", dir)
		}
	}
}

func sameDir(t *testing.T, a, b string) bool {
	t.Helper()
	x, errA := os.Stat(a)
	y, errB := os.Stat(b)
	return errA == nil && errB == nil && os.SameFile(x, y)
}
