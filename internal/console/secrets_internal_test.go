package console

import (
	"os"
	"syscall"
	"testing"
)

type secretFileInfo struct {
	os.FileInfo
	stat *syscall.Stat_t
}

func (f secretFileInfo) Sys() any { return f.stat }

func TestSecretsFileOwnership(t *testing.T) {
	own := uint32(os.Geteuid())
	for _, tc := range []struct {
		uid  uint32
		want bool
	}{{own, true}, {own + 1, false}} {
		if ownedByConsole(secretFileInfo{stat: &syscall.Stat_t{Uid: tc.uid}}) != tc.want {
			t.Fatal("secrets ownership check failed")
		}
	}
}
