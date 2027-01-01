package scripts_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestX151InstallerRefusesDirectoryAtBinaryPath(t *testing.T) {
	needTools(t)
	release := fakeRelease(t, "linux", "amd64")
	for _, binary := range []string{"atc-tower", "atcd", "atc"} {
		for _, link := range []bool{false, true} {
			name := binary + "/directory"
			if link {
				name = binary + "/symlink"
			}
			t.Run(name, func(t *testing.T) {
				prefix := t.TempDir()
				for _, b := range []string{"atc-tower", "atcd", "atc"} {
					if b != binary {
						if err := os.WriteFile(filepath.Join(prefix, b), []byte("original"), 0755); err != nil {
							t.Fatal(err)
						}
					}
				}
				target := filepath.Join(prefix, binary)
				if link {
					if err := os.Symlink(t.TempDir(), target); err != nil {
						t.Fatal(err)
					}
				} else if err := os.Mkdir(target, 0755); err != nil {
					t.Fatal(err)
				}
				result := runInstall(t, "sh", []string{"CODEATC_DOWNLOAD_URL=" + release}, "--version", fakeVersion, "--prefix", prefix)
				if result.err == nil {
					t.Fatal("installer accepted directory at binary destination")
				}
				if !strings.Contains(result.out, "is a directory") {
					t.Fatal("missing directory diagnostic")
				}
				for _, b := range []string{"atc-tower", "atcd", "atc"} {
					if b == binary {
						continue
					}
					data, err := os.ReadFile(filepath.Join(prefix, b))
					if err != nil || string(data) != "original" {
						t.Fatal("preflight replaced another binary")
					}
				}
			})
		}
	}
}
