package proc

import (
	"context"
	"errors"
	"os"
	"testing"

	"golang.org/x/sys/unix"
)

func TestDarwinEnvironmentUsesKernelOwnershipAndExactBoundaries(t *testing.T) {
	for _, tc := range []struct {
		name                 string
		effectiveUID         uint32
		infoError, argsError error
		malformed, cancelled bool
		wantError            error
		wantReads            int
	}{
		{name: "own", effectiveUID: uint32(os.Getuid()), wantReads: 1},
		{name: "other effective user", effectiveUID: uint32(os.Getuid() + 1), wantError: os.ErrPermission},
		{name: "gone", infoError: unix.ESRCH, wantError: unix.ESRCH},
		{name: "unreadable", effectiveUID: uint32(os.Getuid()), argsError: unix.EPERM, wantError: unix.EPERM, wantReads: 1},
		{name: "malformed", effectiveUID: uint32(os.Getuid()), malformed: true, wantReads: 1},
		{name: "cancelled", cancelled: true, wantError: context.Canceled},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for _, marker := range []bool{false, true} {
				reads, checks := 0, 0
				s := psSource{
					run: func(context.Context, []string, string, ...string) ([]byte, error) {
						t.Fatal("environment read forked a child")
						return nil, nil
					},
					sysctlInfo: func(name string, args ...int) (*unix.KinfoProc, error) {
						checks++
						if name != "kern.proc.pid" || len(args) != 1 || args[0] != 42 {
							t.Fatal("wrong ownership query")
						}
						info := &unix.KinfoProc{}
						info.Eproc.Ucred.Uid = tc.effectiveUID
						return info, tc.infoError
					},
					sysctlRaw: func(name string, args ...int) ([]byte, error) {
						reads++
						if name != "kern.procargs2" || len(args) != 1 || args[0] != 42 {
							t.Fatal("wrong argv/env query")
						}
						if tc.malformed {
							return []byte{1, 0}, nil
						}
						return processArgsFixture([]string{"claude", "ATC_LANE_ID=argument", "ATC_FAKE_AGENT=1"}, []string{"ATC_PROJECT=example"}), tc.argsError
					},
				}
				ctx, cancel := context.WithCancel(t.Context())
				if tc.cancelled {
					cancel()
				}
				var err error
				if marker {
					var test bool
					test, err = s.TestProcess(ctx, 42)
					if test {
						t.Fatal("argv became a test marker")
					}
				} else {
					var lane LaneEnvironment
					lane, err = s.LaneEnvironment(ctx, 42)
					if tc.name == "own" && (lane.Project != "example" || lane.LaneID != "") {
						t.Fatal("argv became lane metadata")
					}
				}
				cancel()
				if tc.malformed {
					if err == nil {
						t.Fatal("malformed layout accepted")
					}
				} else if !errors.Is(err, tc.wantError) {
					t.Fatalf("error: %v", err)
				}
				if reads != tc.wantReads || (tc.cancelled && checks != 0) {
					t.Fatal("environment read before ownership/context check")
				}
			}
		})
	}
}

func TestDarwinTmuxChildWaitsForExec(t *testing.T) {
	for _, tc := range []struct {
		name, child, parent string
		parentError         error
		wantError           error
	}{
		{name: "forked pane", child: "tmux", parent: "tmux", wantError: ErrEnvironmentPending},
		{name: "server command name", child: "tmux: server", parent: "tmux: server", wantError: ErrEnvironmentPending},
		{name: "exec completed", child: "codex", parent: "tmux"},
		{name: "different parent", child: "tmux", parent: "sh"},
		{name: "parent unreadable", child: "tmux", parentError: unix.EPERM, wantError: unix.EPERM},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for _, marker := range []bool{false, true} {
				reads := 0
				source := psSource{
					run: func(context.Context, []string, string, ...string) ([]byte, error) {
						t.Fatal("environment read forked a child")
						return nil, nil
					},
					sysctlInfo: func(name string, args ...int) (*unix.KinfoProc, error) {
						if name != "kern.proc.pid" || len(args) != 1 {
							t.Fatal("wrong process query")
						}
						info := &unix.KinfoProc{}
						info.Eproc.Ucred.Uid = uint32(os.Getuid())
						switch args[0] {
						case 20:
							copy(info.Proc.P_comm[:], tc.child)
							info.Eproc.Ppid = 10
						case 10:
							copy(info.Proc.P_comm[:], tc.parent)
							return info, tc.parentError
						default:
							t.Fatal("queried an unrelated process")
						}
						return info, nil
					},
					sysctlRaw: func(name string, args ...int) ([]byte, error) {
						reads++
						if name != "kern.procargs2" || len(args) != 1 || args[0] != 20 {
							t.Fatal("wrong environment query")
						}
						return processArgsFixture([]string{tc.child}, []string{"ATC_PROJECT=example"}), nil
					},
				}
				var err error
				if marker {
					var marked bool
					marked, err = source.TestProcess(t.Context(), 20)
					if marked {
						t.Fatal("unmarked environment read as marked")
					}
				} else {
					_, err = source.LaneEnvironment(t.Context(), 20)
				}
				if !errors.Is(err, tc.wantError) {
					t.Fatalf("environment error = %v, want %v", err, tc.wantError)
				}
				if tc.wantError != nil && reads != 0 {
					t.Fatal("read the environment before the fork completed")
				}
				if tc.wantError == nil && reads != 1 {
					t.Fatalf("read the environment %d times, want once", reads)
				}
			}
		})
	}
}

func TestDarwinFlagsKeepQuotedPromptAsOneArgument(t *testing.T) {
	s := psSource{
		run: func(context.Context, []string, string, ...string) ([]byte, error) {
			t.Fatal("flags split ps output although kern.procargs2 was readable")
			return nil, nil
		},
		sysctlRaw: func(name string, args ...int) ([]byte, error) {
			if name != "kern.procargs2" || len(args) != 1 || args[0] != 42 {
				t.Fatal("wrong argument query")
			}
			return processArgsFixture([]string{"codex", "app-server crashes on start, investigate", "--model", "alpha"}, nil), nil
		},
	}
	flags, err := s.Flags(t.Context(), 42)
	if err != nil {
		t.Fatal(err)
	}
	if len(flags) != 1 || flags[0] != "--model" {
		t.Fatalf("flags = %q, want only --model", flags)
	}
}

func TestDarwinOwnerReadsKernelCredentials(t *testing.T) {
	s := psSource{sysctlInfo: func(name string, args ...int) (*unix.KinfoProc, error) {
		if name != "kern.proc.pid" || len(args) != 1 || args[0] != 42 {
			t.Fatal("wrong ownership query")
		}
		info := &unix.KinfoProc{}
		info.Eproc.Ucred.Uid = 501
		return info, nil
	}}
	uid, err := s.Owner(t.Context(), 42)
	if err != nil || uid != 501 {
		t.Fatalf("owner = %d, %v", uid, err)
	}
}
