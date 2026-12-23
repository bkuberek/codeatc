package scripts_test

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

const fakeVersion = "0.3.0"

// fakeBinary is a tiny shell script that stands in for a release binary and answers --version.
func fakeBinary(name string) string {
	return "#!/bin/sh\necho '" + name + " " + fakeVersion + " (fake)'\n"
}

// fakeRelease writes codeatc_<version>_<os>_<arch>.tar.gz, as GoReleaser lays it out (the three binaries and the lab
// link at the archive root), and a matching checksums.txt into a new directory, and returns the directory.
func fakeRelease(t *testing.T, osName, arch string) string {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	for _, name := range []string{"atc-tower", "atcd", "atc"} {
		body := fakeBinary(name)
		hdr := &tar.Header{Name: name, Mode: 0o755, Size: int64(len(body)), Typeflag: tar.TypeReg}
		if err := tw.WriteHeader(hdr); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write([]byte(body)); err != nil {
			t.Fatal(err)
		}
	}
	link := &tar.Header{Name: "lab", Linkname: "atc", Mode: 0o777, Typeflag: tar.TypeSymlink}
	if err := tw.WriteHeader(link); err != nil {
		t.Fatal(err)
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}

	dir := t.TempDir()
	archive := "codeatc_" + fakeVersion + "_" + osName + "_" + arch + ".tar.gz"
	if err := os.WriteFile(filepath.Join(dir, archive), buf.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(buf.Bytes())
	other := strings.Repeat("0", 64)
	checksums := other + "  codeatc_" + fakeVersion + "_other_arch.tar.gz\n" + hex.EncodeToString(sum[:]) + "  " + archive + "\n"
	if err := os.WriteFile(filepath.Join(dir, "checksums.txt"), []byte(checksums), 0o644); err != nil {
		t.Fatal(err)
	}
	return dir
}

// installRun is the outcome of one run of install.sh.
type installRun struct {
	out    string
	err    error
	prefix string
}

// runInstall runs install.sh with the shell, a throwaway HOME, the fake platform linux/amd64, and no network
// variable but the ones in env. It returns the combined output.
func runInstall(t *testing.T, shell string, env []string, args ...string) installRun {
	t.Helper()
	script, err := filepath.Abs("install.sh")
	if err != nil {
		t.Fatal(err)
	}
	home := t.TempDir()
	prefix := filepath.Join(t.TempDir(), "bin")
	cmd := exec.Command(shell, append([]string{script, "--prefix", prefix}, args...)...)
	cmd.Dir = t.TempDir()
	cmd.Env = append([]string{
		"PATH=" + os.Getenv("PATH"),
		"HOME=" + home,
		"TMPDIR=" + t.TempDir(),
		"CODEATC_OS=linux",
		"CODEATC_ARCH=x86_64",
	}, env...)
	out, err := cmd.CombinedOutput()
	return installRun{out: string(out), err: err, prefix: prefix}
}

// needTools skips the test when the shell or tar is missing.
func needTools(t *testing.T) {
	t.Helper()
	for _, tool := range []string{"sh", "tar"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skipf("%s not installed", tool)
		}
	}
}

// installedShells lists the POSIX shells on this machine that the script is run under.
func installedShells() []string {
	var shells []string
	for _, name := range []string{"sh", "dash", "bash"} {
		if path, err := exec.LookPath(name); err == nil {
			shells = append(shells, path)
		}
	}
	return shells
}

func checkInstalled(t *testing.T, prefix string) {
	t.Helper()
	for _, name := range []string{"atc-tower", "atcd", "atc"} {
		path := filepath.Join(prefix, name)
		info, err := os.Lstat(path)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if !info.Mode().IsRegular() || info.Mode().Perm()&0o111 != 0o111 {
			t.Fatalf("%s: mode %v, want a regular executable file", name, info.Mode())
		}
		out, err := exec.Command(path, "--version").CombinedOutput()
		if err != nil || !strings.HasPrefix(string(out), name+" "+fakeVersion) {
			t.Fatalf("%s --version = %q, %v", name, out, err)
		}
	}
	target, err := os.Readlink(filepath.Join(prefix, "lab"))
	if err != nil || target != "atc" {
		t.Fatalf("lab links to %q, %v; want atc", target, err)
	}
	entries, err := os.ReadDir(prefix)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 4 {
		t.Fatalf("%d entries in the install directory, want the three binaries and lab", len(entries))
	}
}

func TestInstallFromDirectory(t *testing.T) {
	needTools(t)
	for _, shell := range installedShells() {
		t.Run(filepath.Base(shell), func(t *testing.T) {
			release := fakeRelease(t, "linux", "amd64")
			// A plain directory, a file:// URL, and a trailing slash all name the same place; the version comes with and
			// without its v.
			for i, base := range []string{release, "file://" + release, release + "/"} {
				version := []string{"0.3.0", "v0.3.0", "0.3.0"}[i]
				run := runInstall(t, shell, []string{"CODEATC_DOWNLOAD_URL=" + base}, "--version", version)
				if run.err != nil {
					t.Fatalf("install from %s: %v\n%s", base, run.err, run.out)
				}
				checkInstalled(t, run.prefix)
				if !strings.Contains(run.out, "atc-tower setup local") {
					t.Fatalf("no next steps in the output:\n%s", run.out)
				}
			}
		})
	}
}

func TestInstallTwiceReplacesTheBinaries(t *testing.T) {
	needTools(t)
	release := fakeRelease(t, "linux", "amd64")
	env := []string{"CODEATC_DOWNLOAD_URL=" + release, "CODEATC_VERSION=" + fakeVersion}
	run := runInstall(t, "sh", env)
	if run.err != nil {
		t.Fatalf("first install: %v\n%s", run.err, run.out)
	}
	script, _ := filepath.Abs("install.sh")
	cmd := exec.Command("sh", script, "--prefix", run.prefix)
	cmd.Env = append([]string{"PATH=" + os.Getenv("PATH"), "HOME=" + t.TempDir(), "CODEATC_OS=linux", "CODEATC_ARCH=amd64"}, env...)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("second install: %v\n%s", err, out)
	}
	checkInstalled(t, run.prefix)
}

func TestInstallEnvironmentPrefix(t *testing.T) {
	needTools(t)
	release := fakeRelease(t, "linux", "amd64")
	dir := filepath.Join(t.TempDir(), "elsewhere")
	// The flag wins over the variable; here only the variable is set, through a script run without --prefix.
	script, _ := filepath.Abs("install.sh")
	env := []string{
		"PATH=" + os.Getenv("PATH"), "HOME=" + t.TempDir(), "CODEATC_OS=Linux",
		"CODEATC_INSTALL_DIR=" + dir, "CODEATC_VERSION=" + fakeVersion, "CODEATC_DOWNLOAD_URL=" + release,
	}
	cmd := exec.Command("sh", script)
	cmd.Env = append(env, "CODEATC_ARCH=aarch64")
	out, err := cmd.CombinedOutput()
	if err == nil || !strings.Contains(string(out), "codeatc_0.3.0_linux_arm64.tar.gz") {
		t.Fatalf("an arm64 request for an amd64 release: want a failure naming the arm64 archive, got %v\n%s", err, out)
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatalf("a failed install created %s", dir)
	}
	cmd = exec.Command("sh", script)
	cmd.Env = append(env, "CODEATC_ARCH=x86_64")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("install: %v\n%s", err, out)
	}
	checkInstalled(t, dir)
}

func TestInstallLatestVersion(t *testing.T) {
	needTools(t)
	release := fakeRelease(t, "linux", "amd64")
	api := filepath.Join(t.TempDir(), "latest.json")
	if err := os.WriteFile(api, []byte("{\n  \"url\": \"x\",\n  \"tag_name\": \"v0.3.0\",\n  \"draft\": false\n}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	run := runInstall(t, "sh", []string{"CODEATC_DOWNLOAD_URL=" + release, "CODEATC_API_URL=" + api})
	if run.err != nil {
		t.Fatalf("install: %v\n%s", run.err, run.out)
	}
	checkInstalled(t, run.prefix)
}

func TestInstallBadChecksumInstallsNothing(t *testing.T) {
	needTools(t)
	release := fakeRelease(t, "linux", "amd64")
	archive := "codeatc_" + fakeVersion + "_linux_amd64.tar.gz"
	bad := strings.Repeat("a", 64) + "  " + archive + "\n"
	if err := os.WriteFile(filepath.Join(release, "checksums.txt"), []byte(bad), 0o644); err != nil {
		t.Fatal(err)
	}
	run := runInstall(t, "sh", []string{"CODEATC_DOWNLOAD_URL=" + release}, "--version", fakeVersion)
	if run.err == nil {
		t.Fatalf("a bad checksum was accepted:\n%s", run.out)
	}
	if !strings.Contains(run.out, "checksum mismatch") {
		t.Fatalf("the error does not name the checksum:\n%s", run.out)
	}
	if _, err := os.Stat(run.prefix); !os.IsNotExist(err) {
		t.Fatalf("a failed install created %s (%v)", run.prefix, err)
	}
}

func TestInstallFailures(t *testing.T) {
	needTools(t)
	release := fakeRelease(t, "linux", "amd64")
	if err := os.WriteFile(filepath.Join(release, "checksums.txt"), []byte(strings.Repeat("b", 64)+"  something-else.tar.gz\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name string
		env  []string
		args []string
		want string
	}{
		{"no entry in checksums.txt", []string{"CODEATC_DOWNLOAD_URL=" + release}, []string{"--version", fakeVersion}, "no entry"},
		{"missing archive", []string{"CODEATC_DOWNLOAD_URL=" + t.TempDir()}, []string{"--version", fakeVersion}, "could not download"},
		{"unsupported system", []string{"CODEATC_OS=windows"}, []string{"--version", fakeVersion}, "unsupported operating system"},
		{"unsupported architecture", []string{"CODEATC_ARCH=riscv64"}, []string{"--version", fakeVersion}, "unsupported architecture"},
		{"not a version", nil, []string{"--version", "latest; rm -rf /"}, "not a version"},
		{"plain http", []string{"CODEATC_DOWNLOAD_URL=http://example.invalid/x"}, []string{"--version", fakeVersion}, "only https://"},
		{"unknown option", nil, []string{"--bogus"}, "unknown option"},
		{"relative prefix", nil, []string{"--prefix", "bin", "--version", fakeVersion}, "absolute"},
		{"latest without an API", []string{"CODEATC_API_URL=/nonexistent/latest.json"}, nil, "latest release"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			run := runInstall(t, "sh", tc.env, tc.args...)
			if run.err == nil || !strings.Contains(run.out, tc.want) {
				t.Fatalf("want a failure with %q, got %v\n%s", tc.want, run.err, run.out)
			}
			if _, err := os.Stat(run.prefix); err == nil {
				t.Fatalf("a failed install created %s", run.prefix)
			}
		})
	}
}

func TestInstallKeepsAnOldLabFile(t *testing.T) {
	needTools(t)
	release := fakeRelease(t, "linux", "amd64")
	run := runInstall(t, "sh", []string{"CODEATC_DOWNLOAD_URL=" + release}, "--version", fakeVersion)
	if run.err != nil {
		t.Fatalf("install: %v\n%s", run.err, run.out)
	}
	lab := filepath.Join(run.prefix, "lab")
	if err := os.Remove(lab); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(lab, []byte("old lab\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	script, _ := filepath.Abs("install.sh")
	cmd := exec.Command("sh", script, "--prefix", run.prefix, "--version", fakeVersion)
	cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + t.TempDir(), "CODEATC_OS=linux", "CODEATC_ARCH=amd64", "CODEATC_DOWNLOAD_URL=" + release}
	out, err := cmd.CombinedOutput()
	if err != nil || !strings.Contains(string(out), "left alone") {
		t.Fatalf("want a warning that lab was left alone, got %v\n%s", err, out)
	}
	if body, _ := os.ReadFile(lab); string(body) != "old lab\n" {
		t.Fatalf("lab was replaced: %q", body)
	}
}

func TestInstallDryRunWritesNothing(t *testing.T) {
	needTools(t)
	// The default download URL is the real one; a dry run must not reach it, so the proof is that it succeeds with
	// no network access in this test and creates nothing.
	run := runInstall(t, "sh", nil, "--version", fakeVersion, "--dry-run")
	if run.err != nil {
		t.Fatalf("dry run: %v\n%s", run.err, run.out)
	}
	for _, want := range []string{
		"https://github.com/bkuberek/codeatc/releases/download/v0.3.0/codeatc_0.3.0_linux_amd64.tar.gz",
		"checksums.txt",
		"would install " + filepath.Join(run.prefix, "atc-tower"),
		"would link " + filepath.Join(run.prefix, "lab") + " to atc",
		"nothing was downloaded or written",
	} {
		if !strings.Contains(run.out, want) {
			t.Fatalf("dry run output lacks %q:\n%s", want, run.out)
		}
	}
	if _, err := os.Stat(run.prefix); !os.IsNotExist(err) {
		t.Fatalf("a dry run created %s (%v)", run.prefix, err)
	}

	// Without a version it looks the latest up only in words.
	run = runInstall(t, "sh", []string{"CODEATC_API_URL=/nonexistent/latest.json"}, "--dry-run")
	if run.err != nil || !strings.Contains(run.out, "would look up the latest release") {
		t.Fatalf("dry run without a version: %v\n%s", run.err, run.out)
	}
	if _, err := os.Stat(run.prefix); !os.IsNotExist(err) {
		t.Fatalf("a dry run created %s", run.prefix)
	}
}

func TestInstallDryRunOnARealRelease(t *testing.T) {
	needTools(t)
	release := fakeRelease(t, "linux", "amd64")
	before := dirNames(t, release)
	run := runInstall(t, "sh", []string{"CODEATC_DOWNLOAD_URL=" + release}, "--version", fakeVersion, "--dry-run")
	if run.err != nil {
		t.Fatalf("dry run: %v\n%s", run.err, run.out)
	}
	if after := dirNames(t, release); after != before {
		t.Fatalf("the release directory changed: %s then %s", before, after)
	}
	if _, err := os.Stat(run.prefix); !os.IsNotExist(err) {
		t.Fatalf("a dry run created %s", run.prefix)
	}
}

func dirNames(t *testing.T, dir string) string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	return strings.Join(names, ",")
}

func TestInstallHelp(t *testing.T) {
	needTools(t)
	run := runInstall(t, "sh", nil, "--help")
	if run.err != nil || !strings.Contains(run.out, "--dry-run") {
		t.Fatalf("--help: %v\n%s", run.err, run.out)
	}
	if _, err := os.Stat(run.prefix); !os.IsNotExist(err) {
		t.Fatalf("--help created %s", run.prefix)
	}
}

func TestInstallScriptShellcheck(t *testing.T) {
	path, err := exec.LookPath("shellcheck")
	if err != nil {
		t.Skip("shellcheck not installed")
	}
	if out, err := exec.Command(path, "--shell=sh", "install.sh").CombinedOutput(); err != nil {
		t.Fatalf("shellcheck:\n%s", out)
	}
}

func TestInstallScriptIsPOSIX(t *testing.T) {
	body, err := os.ReadFile("install.sh")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(string(body), "#!/bin/sh\n") {
		t.Fatal("install.sh does not start with #!/bin/sh")
	}
	if !regexp.MustCompile(`(?m)^set -eu$`).Match(body) {
		t.Fatal("install.sh does not set -eu")
	}
	for _, bashism := range []string{"[[ ", "function ", "local ", "<<<", "$'", "${BASH", "source ", "echo -e", "sudo "} {
		for i, line := range strings.Split(string(body), "\n") {
			if strings.HasPrefix(strings.TrimSpace(line), "#") {
				continue
			}
			if strings.Contains(line, bashism) {
				t.Errorf("install.sh line %d has %q: %s", i+1, bashism, line)
			}
		}
	}
	for _, shell := range installedShells() {
		if out, err := exec.Command(shell, "-n", "install.sh").CombinedOutput(); err != nil {
			t.Errorf("%s -n install.sh: %v\n%s", shell, err, out)
		}
	}
}

func TestFormulaMatchesTheReleaseArchives(t *testing.T) {
	formula, err := os.ReadFile(filepath.Join("..", "packaging", "homebrew", "codeatc.rb"))
	if err != nil {
		t.Fatal(err)
	}
	releaser, err := os.ReadFile(filepath.Join("..", ".goreleaser.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(releaser), `name_template: "codeatc_{{ .Version }}_{{ .Os }}_{{ .Arch }}"`) {
		t.Fatal(".goreleaser.yaml no longer names archives codeatc_<version>_<os>_<arch>; update the formula and install.sh")
	}
	for _, platform := range []string{"darwin_arm64", "darwin_amd64", "linux_arm64", "linux_amd64"} {
		want := `url "https://github.com/bkuberek/codeatc/releases/download/v#{version}/codeatc_#{version}_` + platform + `.tar.gz"`
		if !strings.Contains(string(formula), want) {
			t.Errorf("formula has no %s", want)
		}
		if !strings.Contains(string(formula), `sha256 "REPLACE_WITH_SHA256_`+strings.ToUpper(platform)+`"`) &&
			!regexp.MustCompile(`sha256 "[0-9a-f]{64}"`).Match(formula) {
			t.Errorf("formula has no sha256 or placeholder for %s", platform)
		}
	}
	for _, want := range []string{`depends_on "tmux"`, "test do", `"#{bin}/atc --version"`, `"atc" => "lab"`, "atc-tower setup local"} {
		if !strings.Contains(string(formula), want) {
			t.Errorf("formula lacks %s", want)
		}
	}
}
