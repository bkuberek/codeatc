// Package logintest holds fake provider CLIs for the tests of provider sign-in (terminal.md, "Provider sign-in"):
// shell scripts that print what Claude Code's `auth login` and Codex's `login --device-auth` print, take a code in
// a PTY, and answer `auth status` and `login status` from a file. They are invented and hold no real link or code.
package logintest

import (
	"os"
	"path/filepath"
	"testing"
)

// The code of the fake CLIs: the one they accept, and a well-shaped one they refuse.
const (
	GoodCode = "GOODCODE0123456789abcdefghij#state0123456789"
	BadCode  = "BADCODE00123456789abcdefghij#state0123456789"
)

// FakeClaude behaves as Claude Code's `auth login` does: it prints the link, prompts for the code, accepts
// GoodCode, refuses a well-shaped other code, and asks again for one without a #. Like the real CLI it keeps its
// sign-in under CLAUDE_CONFIG_DIR, else ~/.claude: `auth status` exits 0 when the file signed-in is there. It writes
// its environment to the file environ beside it, so a test can check what reached it. Before its link it waits the seconds the file slow holds, and the file mode makes
// it exit at once (early), never print a link (nolink), hang after the code (hang), print its first prompt late
// (lateprompt), or behave as a terminal UI that draws its prompt again after Enter, label and input on lines of their
// own (tui), and that then refuses the code and asks again (tuireject). It writes its PID and a
// child's PID to the files pid and child, so a test can check that the whole process group was killed.
const FakeClaude = `#!/bin/sh
dir=$(dirname "$0")
root="${CLAUDE_CONFIG_DIR:-$HOME/.claude}"
case "$1" in
--version) echo "9.9.9 (Claude Code)"; exit 0 ;;
esac
if [ "$1 $2" = "auth status" ]; then
  [ -f "$root/signed-in" ] && exit 0
  exit 1
fi
env > "$dir/environ"
echo "$@" > "$dir/args"
echo $$ > "$dir/pid"
sleep 1000 &
echo $! > "$dir/child"
mode=$(cat "$dir/mode" 2>/dev/null)
[ -f "$dir/slow" ] && sleep "$(cat "$dir/slow")"
case "$mode" in
tui|tuireject)
  # A terminal UI: the label and the input on lines of their own, and the prompt drawn again, empty, after Enter.
  printf '\033]8;;https://claude.ai/oauth/authorize?code=true&state=example\007https://claude.ai/oauth/authorize?code=true&state=example\033]8;;\007\r\n'
  printf 'Paste code here if prompted >\r\n'
  read code
  printf '\033[2J\033[HPaste code here if prompted >\r\n\r\n'
  if [ "$mode" = tuireject ]; then
    printf "That code wasn't accepted. Try again.\r\n"
    printf 'Paste code here if prompted >\r\n'
    read again
    exit 1
  fi
  printf 'Finishing sign-in\342\200\246\r\n'
  sleep 0.3
  printf '\033[2J\033[HPaste code here if prompted >\r\n\r\n'
  case "$code" in GOODCODE*) mkdir -p "$root"; touch "$root/signed-in"; printf 'Login successful.\r\n'; exit 0 ;; esac
  exit 1 ;;
lateprompt)
  printf '\033]8;;https://claude.ai/oauth/authorize?code=true&state=example\007https://claude.ai/oauth/authorize?code=true&state=example\033]8;;\007\r\n'
  sleep 0.5
  printf 'Paste code here if prompted > '
  read code
  case "$code" in GOODCODE*) mkdir -p "$root"; touch "$root/signed-in"; printf 'Login successful.\r\n'; exit 0 ;; esac
  exit 1 ;;
early) echo "error: unknown option '--claudeai'"; exit 2 ;;
nolink) echo "Opening browser to sign in"; sleep 1000 ;;
esac
printf 'Opening browser to sign in\342\200\246\r\nIf the browser did not open, visit:\r\n'
printf '\033]8;;https://claude.ai/oauth/authorize?code=true&state=example\007\033[94mhttps://claude.ai/oauth/authorize?code=true&state=example\033[39m\033]8;;\007\r\n'
printf 'Paste code here if prompted > '
read code
[ "$mode" = hang ] && sleep 1000
case "$code" in
GOODCODE*) printf 'Finishing sign-in\342\200\246\r\n'; mkdir -p "$root"; touch "$root/signed-in"; printf 'Login successful.\r\n'; exit 0 ;;
*'#'*) printf 'Finishing sign-in\342\200\246\r\n'; printf "Couldn't log in: That code wasn't accepted. It may be incomplete, expired, already used, or from an earlier sign-in attempt.\r\n"; exit 1 ;;
*) printf "That doesn't look like the full code. Copy all of it, including the # in the middle.\r\n"; printf 'Paste code here if prompted > '; read again; exit 1 ;;
esac
`

// FakeCodex behaves as Codex's `login --device-auth` does: it prints the link and a device code and waits until the
// file approved beside it says the owner finished on the page. It keeps its sign-in under CODEX_HOME, else ~/.codex.
const FakeCodex = `#!/bin/sh
dir=$(dirname "$0")
root="${CODEX_HOME:-$HOME/.codex}"
case "$1" in
--version) echo "codex-cli 0.172.0"; exit 0 ;;
esac
if [ "$1 $2" = "login status" ]; then
  [ -f "$root/signed-in" ] && exit 0
  exit 1
fi
env > "$dir/environ"
echo "$@" > "$dir/args"
echo $$ > "$dir/pid"
printf '\r\nFollow these steps to sign in with ChatGPT using device code authorization:\r\n\r\n'
printf '1. Open this link in your browser and sign in to your account\r\n   \033[94mhttps://auth.openai.com/codex/device\033[0m\r\n\r\n'
printf '2. Enter this one-time code \033[90m(expires in 15 minutes)\033[0m\r\n   \033[94mWXYZ-98765\033[0m\r\n'
while [ ! -f "$dir/approved" ]; do sleep 0.05; done
mkdir -p "$root"
touch "$root/signed-in"
printf 'Successfully logged in\r\n'
exit 0
`

// Environ is the environment of atcd in a test of sign-in: a home directory of the test's own, so the fakes never
// write the real one.
func Environ(home string) func() []string {
	return func() []string {
		return []string{"HOME=" + home, "USER=alpha", "LOGNAME=alpha", "SHELL=/bin/sh", "LANG=C.UTF-8"}
	}
}

// Install writes the fake claude and codex into dir.
func Install(t testing.TB, dir string) {
	t.Helper()
	for name, script := range map[string]string{"claude": FakeClaude, "codex": FakeCodex} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(script), 0o755); err != nil {
			t.Fatal(err)
		}
	}
}
