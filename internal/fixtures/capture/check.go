package capture

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// checkedKeys are the keys that must never hold text: their value is the placeholder, or a structure that holds
// only placeholders and block types (session-discovery.md, "Redaction check").
var checkedKeys = set("text", "content", "prompt", "arguments", "output", "last_agent_message", "base_instructions")

// commonAccounts are account names that are also words of the records, so the account-name check skips them.
var commonAccounts = set("root", "user", "runner", "ubuntu", "admin", "nobody", "vagrant", "ec2-user")

var emailRe = regexp.MustCompile(`[\w.+-]+@[\w-]+\.[\w.-]+`)

// Check scans a directory of fixtures for what redaction must have removed, and returns one line per problem:
// the real home directory or an email address anywhere in a file, the user's account name, a key named text,
// content, prompt, arguments, output, last_agent_message or base_instructions with a value other than a
// placeholder, and any file whose name ends in .key. An empty home or user skips that check.
func Check(dir, home, user string) []string {
	var problems []string
	add := func(format string, args ...any) { problems = append(problems, fmt.Sprintf(format, args...)) }
	home = strings.TrimRight(home, "/")
	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			return nil
		}
		rel, _ := filepath.Rel(dir, path)
		if strings.HasSuffix(d.Name(), ".key") {
			add("%s: a .key file", rel)
			return nil
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		if len(home) > 1 && home != "/home/user" && bytes.Contains(data, []byte(home)) {
			add("%s: holds the real home directory", rel)
		}
		if m := emailRe.Find(data); m != nil {
			add("%s: holds an email address (%s)", rel, redactForReport(m))
		}
		if len(user) >= 3 && !commonAccounts[user] && bytes.Contains(data, []byte(user)) {
			add("%s: holds the account name", rel)
		}
		switch filepath.Ext(path) {
		case ".json":
			checkJSON(rel, data, d.Name() != "expected.json", add)
		case ".jsonl":
			for i, line := range bytes.Split(data, []byte("\n")) {
				if len(bytes.TrimSpace(line)) > 0 {
					checkJSON(fmt.Sprintf("%s:%d", rel, i+1), line, true, add)
				}
			}
		}
		return nil
	})
	if err != nil {
		add("%s: %v", dir, err)
	}
	return problems
}

// redactForReport shortens what a problem names, so the report does not itself carry the secret.
func redactForReport(b []byte) string {
	s := string(b)
	if len(s) > 6 {
		return s[:3] + "..."
	}
	return s
}

// checkJSON checks one JSON document. times says whether a number that looks like an epoch time must sit under a
// key the redactor shifts; expected.json is atcd's own output, whose times come from shifted inputs, and skips it.
func checkJSON(where string, data []byte, times bool, add func(string, ...any)) {
	var v any
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	if err := dec.Decode(&v); err != nil {
		add("%s: not JSON: %v", where, err)
		return
	}
	walkJSON(where, v, "", times, add)
}

func walkJSON(where string, v any, key string, times bool, add func(string, ...any)) {
	switch x := v.(type) {
	case json.Number:
		if times && unshiftedTime(key, x) {
			add("%s: key %s holds a number that looks like an epoch time the redactor does not shift", where, key)
		}
	case map[string]any:
		for k, child := range x {
			if checkedKeys[k] && !holdsNoText(child, "") {
				add("%s: key %s holds more than a placeholder", where, k)
			}
			walkJSON(where, child, k, times, add)
		}
	case []any:
		for _, child := range x {
			walkJSON(where, child, key, times, add)
		}
	}
}

// holdsNoText says a value under a checked key carries no prose. A string is the placeholder; a fake ID or a
// redacted path, which the redactor writes for an ID or a path found inside a structure; or the value of an
// allowlisted key such as type or model. An array or object holds nothing else, and a number, a boolean or null
// carries no text.
func holdsNoText(v any, key string) bool {
	switch x := v.(type) {
	case string:
		return x == Placeholder || keepStringKeys[key] || uuidRe.FindString(x) == x || strings.HasPrefix(x, "fx_") ||
			prefixedIDRe.FindString(x) == x || x == "/home/user" || strings.HasPrefix(x, "/home/user/")
	case map[string]any:
		for k, child := range x {
			if !holdsNoText(child, k) {
				return false
			}
		}
	case []any:
		for _, child := range x {
			if !holdsNoText(child, key) {
				return false
			}
		}
	}
	return true
}

// looksLikeEpoch says whether a number reads as a time between 2017 and 2049, in epoch seconds or milliseconds,
// whole or fractional. No count, size or token total of a record comes near either range.
func looksLikeEpoch(n json.Number) bool {
	f, err := n.Float64()
	if err != nil {
		return false
	}
	return (f >= 1.5e9 && f < 2.5e9) || (f >= 1.5e12 && f < 2.5e12)
}

// unshiftedTime says whether a number under key looks like an epoch time that the redactor would leave as it
// is: one under a key it does not shift.
func unshiftedTime(key string, n json.Number) bool {
	return looksLikeEpoch(n) && !timeMsKeys[key] && !timeSecKeys[key]
}
