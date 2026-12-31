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
	// DialogAutoMode asks "Make auto mode your default permission mode?", once per signed-in account, in a session
	// that starts in another mode; its choices are "Yes, set auto mode as my default permission mode" (selected) and
	// "No, keep <the session's mode>".
	DialogAutoMode = "auto_mode"
	// DialogBypass is the warning of a configuration that has not accepted Bypass Permissions mode: "No, exit"
	// (selected) or "Yes, I accept".
	DialogBypass = "bypass"
)

// FirstRun is a first-run dialog open at the bottom of a screen.
type FirstRun struct {
	// Kind is one of the Dialog constants.
	Kind string
	// Repository says a trust dialog asks about a repository, whose rows name the repository and the folder it was
	// opened from, rather than a folder.
	Repository bool
	// Yes says the selection is on the dialog's "Yes" choice: "Yes, I trust this …" of a trust dialog, "Yes, set auto
	// mode as my default permission mode" of the auto mode dialog, or "Yes, I accept" of the bypass warning.
	Yes bool
	// Keep is the mode the auto mode dialog's "No, keep …" choice keeps, as it reads ("bypass permissions").
	Keep string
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
	loginChoice = regexp.MustCompile(`^(❯ )?([1-9])\. \S`)
	autoYes     = regexp.MustCompile(`^(❯ )?Yes, set auto mode as my default permission mode$`)
	autoNo      = regexp.MustCompile(`^(❯ )?No, keep (\S.*)$`)
	bypassNo    = regexp.MustCompile(`^(❯ )?No, exit$`)
	bypassYes   = regexp.MustCompile(`^(❯ )?Yes, I accept$`)
	// autoFooter is the auto mode dialog's key hint: "esc to decline" in the capture, "esc to cancel" as the other
	// dialogs read.
	autoFooter = regexp.MustCompile(`^enter to confirm · esc to (decline|cancel)$`)
	// startFooter is the key hint under the dialogs of Claude Code's that take the whole screen before its prompt:
	// the trust, bypass warning and API key dialogs end "esc to cancel", the added directory dialog "esc to exit",
	// the MCP server dialog "esc to reject", and the auto mode dialog "esc to decline".
	startFooter = regexp.MustCompile(`^enter to confirm · esc to (cancel|exit|reject|decline)$`)
	// oscLink is an OSC 8 hyperlink mark, which Claude Code puts around its "Learn more" link.
	oscLink = regexp.MustCompile(`\x1b\][^\x07\x1b]*(?:\x07|\x1b\\)`)
)

const (
	// trustFooter and themeFooter are the key hints under the dialogs, the last rows of their screens.
	trustFooter = "enter to confirm · esc to cancel"
	themeFooter = "↑/↓ to navigate · enter to continue"
	// trustWarning starts the row under a trust dialog's paths.
	trustWarning = "Files here can run code without asking."
	// autoTitle and bypassTitle are the titles of the auto mode dialog and the bypass warning.
	autoTitle   = "Make auto mode your default permission mode?"
	bypassTitle = "WARNING: Claude Code running in Bypass Permissions mode"
	// trustPathRows and trustNoteRows bound the rows of a trust dialog's paths and of its warning.
	trustPathRows = 8
	trustNoteRows = 3
	// firstRunRows bounds how far above the bottom the question of the other dialogs may stand.
	firstRunRows = 20
	// startMenuRows bounds how far above the footer of a dialog StartDialog does not know its choices may stand.
	startMenuRows = 8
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
	if autoFooter.MatchString(bottom) {
		if yes, no, ok := readChoices(rows, last, autoYes, autoNo, autoTitle); ok {
			return FirstRun{Kind: DialogAutoMode, Yes: yes[1] != "", Keep: no[2]}, true
		}
	}
	switch {
	case bottom == trustFooter:
		if d, ok := readTrust(rows, last); ok {
			return d, true
		}
		if _, yes, ok := readChoices(rows, last, bypassNo, bypassYes, bypassTitle); ok {
			return FirstRun{Kind: DialogBypass, Yes: yes[1] != ""}, true
		}
		if above(rows, last, "Detected a custom API key in your environment") && above(rows, last, "Do you want to use this API key?") {
			return FirstRun{Kind: DialogAPIKey}, true
		}
	case strings.HasPrefix(bottom, themeFooter) && above(rows, last, "Choose the text style that looks best with your terminal"):
		return FirstRun{Kind: DialogTheme}, true
	case loginChoice.MatchString(bottom) && readLogin(rows, last):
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

// readLogin reads the login menu whose last choice is row last, by its layout: choices numbered from 1 with no row
// between them and exactly one selection marker, a blank row, and "Select login method:" directly above. A heading
// quoted in a permission menu's command preview, above that menu's own choices, is not one.
func readLogin(rows []string, last int) bool {
	i := last
	for i >= 0 && loginChoice.MatchString(strings.TrimSpace(rows[i])) {
		i--
	}
	marks := 0
	for j := i + 1; j <= last; j++ {
		m := loginChoice.FindStringSubmatch(strings.TrimSpace(rows[j]))
		if m[2] != string(rune('1'+j-i-1)) {
			return false
		}
		if m[1] != "" {
			marks++
		}
	}
	return marks == 1 && i >= 1 && strings.TrimSpace(rows[i]) == "" && strings.TrimSpace(rows[i-1]) == "Select login method:"
}

// StartDialog says the screen holds a dialog of Claude Code's that stands in for its prompt, recognized or not: a
// first-run dialog ReadFirstRun reads, or any menu with one selection marker over the footer those dialogs share,
// "enter to confirm · esc to …", as the last row with text. Claude Code 2.1.353 shows two such dialogs that atcd
// does not read, after trust: "Adding a new directory" for a launch's added directories and "New MCP server found in
// this project" for a repository with .mcp.json. Only a session whose provider has not yet said anything is read this
// way (session-discovery.md, "Visible prompt fallback").
func StartDialog(screen string) bool {
	if _, ok := ReadFirstRun(screen); ok {
		return true
	}
	rows := strings.Split(commandANSI.ReplaceAllString(oscLink.ReplaceAllString(screen, ""), ""), "\n")
	last := len(rows) - 1
	for last >= 0 && strings.TrimSpace(rows[last]) == "" {
		last--
	}
	if last < 1 || !startFooter.MatchString(strings.TrimSpace(rows[last])) {
		return false
	}
	marks := 0
	for i := last - 1; i >= 0 && i >= last-startMenuRows; i-- {
		if strings.HasPrefix(strings.TrimSpace(rows[i]), "❯ ") {
			marks++
		}
	}
	return marks == 1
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

// readChoices reads a two-choice dialog whose footer is row last: the upper and lower choices on two rows next to each
// other, with exactly one selection marker, at most one blank row under them, and the title within firstRunRows above
// them. It answers each choice's submatches.
func readChoices(rows []string, last int, upper, lower *regexp.Regexp, title string) (up, low []string, ok bool) {
	i := last - 1
	if i >= 0 && strings.TrimSpace(rows[i]) == "" {
		i--
	}
	if i < 1 {
		return nil, nil, false
	}
	up, low = upper.FindStringSubmatch(strings.TrimSpace(rows[i-1])), lower.FindStringSubmatch(strings.TrimSpace(rows[i]))
	if up == nil || low == nil || (up[1] != "") == (low[1] != "") || !above(rows, i-1, title) {
		return nil, nil, false
	}
	return up, low, true
}
