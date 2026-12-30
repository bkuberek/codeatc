package tmux

import (
	"regexp"
	"strings"
	"unicode"
)

// The dialogs Claude Code shows before its first prompt (terminal.md, "First-run dialogs"), read from the captures of
// Claude Code 2.1.353 in testdata/first-run.
const (
	// DialogTrust is "Trust this folder?" or "Trust this repository?", once per folder or repository.
	DialogTrust = "trust"
	// DialogTheme is the text style picker of a configuration that has never been set up.
	DialogTheme = "theme"
	// DialogLogin is the login method menu of a configuration that is signed out.
	DialogLogin = "login"
	// DialogAPIKey asks whether to use an API key found in the environment.
	DialogAPIKey = "api_key"
)

// FirstRun is a first-run dialog open at the bottom of a screen.
type FirstRun struct {
	// Kind is one of the Dialog constants.
	Kind string
	// Repository says a trust dialog asks about a repository, whose rows name the repository and the folder it was
	// opened from, rather than a folder.
	Repository bool
	// Yes says a trust dialog's selection is on its "Yes, I trust this …" choice, and not on "No, exit".
	Yes bool
	// named is the text of a trust dialog's path rows, joined, with every blank and box border taken out.
	named string
}

// Names says a trust dialog names exactly these paths: the folder, or for a repository dialog the repository and the
// folder it was opened from. A narrow pane wraps a long path inside a box, so the rows are compared joined, with
// every blank taken out of both sides.
func (d FirstRun) Names(repository, folder string) bool {
	if d.Kind != DialogTrust || folder == "" {
		return false
	}
	want := folder
	if d.Repository {
		if repository == "" {
			return false
		}
		want = repository + "Opened from " + folder
	}
	return d.named != "" && d.named == squeeze(want)
}

var (
	trustTitle  = regexp.MustCompile(`^Trust this (folder|repository)\?$`)
	trustNo     = regexp.MustCompile(`^(❯ )?No, exit$`)
	trustYes    = regexp.MustCompile(`^(❯ )?Yes, I trust this (folder|repository)$`)
	loginChoice = regexp.MustCompile(`^(❯ )?[1-9]\. \S`)
	// oscLink is an OSC 8 hyperlink mark, which Claude Code puts around its "Learn more" link.
	oscLink = regexp.MustCompile(`\x1b\][^\x07\x1b]*(?:\x07|\x1b\\)`)
)

const (
	// trustFooter and themeFooter are the key hints under the dialogs, the last rows of their screens.
	trustFooter = "enter to confirm · esc to cancel"
	themeFooter = "↑/↓ to navigate · enter to continue"
	// trustWarning starts the row under a trust dialog's paths.
	trustWarning = "Files here can run code without asking."
	// trustPathRows and trustNoteRows bound the rows of a trust dialog's paths and of its warning.
	trustPathRows = 8
	trustNoteRows = 3
	// firstRunRows bounds how far above the bottom the question of the other dialogs may stand.
	firstRunRows = 20
)

// ReadFirstRun recognizes a first-run dialog that is the active input: its last row is the last row with text on
// the screen. Anything else, a dialog quoted in a conversation above a prompt included, is not one. A trust dialog
// is read exactly: the rule above its title, the title, the paths, the warning, the two choices with one selection
// marker, and the footer, with no other row among them.
func ReadFirstRun(screen string) (FirstRun, bool) {
	var rows []string
	for _, raw := range strings.Split(commandANSI.ReplaceAllString(oscLink.ReplaceAllString(screen, ""), ""), "\n") {
		rows = append(rows, strings.TrimRightFunc(raw, unicode.IsSpace))
	}
	last := len(rows) - 1
	for last >= 0 && strings.TrimSpace(rows[last]) == "" {
		last--
	}
	if last < 0 {
		return FirstRun{}, false
	}
	bottom := strings.TrimSpace(rows[last])
	switch {
	case bottom == trustFooter:
		if d, ok := readTrust(rows, last); ok {
			return d, true
		}
		if above(rows, last, "Detected a custom API key in your environment") && above(rows, last, "Do you want to use this API key?") {
			return FirstRun{Kind: DialogAPIKey}, true
		}
	case strings.HasPrefix(bottom, themeFooter) && above(rows, last, "Choose the text style that looks best with your terminal"):
		return FirstRun{Kind: DialogTheme}, true
	case loginChoice.MatchString(bottom) && above(rows, last, "Select login method:"):
		return FirstRun{Kind: DialogLogin}, true
	}
	return FirstRun{}, false
}

// readTrust reads a trust dialog whose footer is row last. The layout is Claude Code's, row for row: the rule, the
// title, a blank row, the paths, a blank row, the warning (which a narrow pane wraps), a blank row, the two choices,
// a blank row and the footer.
func readTrust(rows []string, last int) (FirstRun, bool) {
	text := func(i int) string {
		if i < 0 {
			return "\x00" // above the screen: matches nothing, not even a blank row
		}
		return strings.TrimSpace(rows[i])
	}
	i := last - 1
	if text(i) != "" {
		return FirstRun{}, false
	}
	yes, no := trustYes.FindStringSubmatch(text(i-1)), trustNo.FindStringSubmatch(text(i-2))
	if yes == nil || no == nil {
		return FirstRun{}, false
	}
	yesMarked, noMarked := yes[1] != "", no[1] != ""
	if yesMarked == noMarked || text(i-3) != "" {
		return FirstRun{}, false
	}
	i -= 4
	for n := 0; !strings.HasPrefix(text(i), trustWarning); n, i = n+1, i-1 {
		if n == trustNoteRows-1 || text(i) == "" || i < 0 {
			return FirstRun{}, false
		}
	}
	if text(i-1) != "" {
		return FirstRun{}, false
	}
	var paths []string
	for i -= 2; text(i) != ""; i-- {
		if i < 0 || len(paths) == trustPathRows {
			return FirstRun{}, false
		}
		paths = append(paths, text(i))
	}
	m := trustTitle.FindStringSubmatch(text(i - 1))
	if len(paths) == 0 || m == nil || m[1] != yes[2] || !rule(text(i-2)) {
		return FirstRun{}, false
	}
	var named strings.Builder
	for j := len(paths) - 1; j >= 0; j-- {
		named.WriteString(squeeze(strings.TrimPrefix(paths[j], "│")))
	}
	return FirstRun{Kind: DialogTrust, Repository: yes[2] == "repository", Yes: yesMarked, named: named.String()}, true
}

// above says a row within firstRunRows above row last reads text.
func above(rows []string, last int, text string) bool {
	for i := last - 1; i >= 0 && i >= last-firstRunRows; i-- {
		if strings.TrimSpace(rows[i]) == text {
			return true
		}
	}
	return false
}

func rule(line string) bool { return line != "" && strings.Trim(line, "─") == "" }

// squeeze takes every blank out of s.
func squeeze(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsSpace(r) {
			return -1
		}
		return r
	}, s)
}
