// Package upstream reads the newest released version of Claude Code and Codex and sets it beside the
// versions the fixtures cover (session-discovery.md, "Test fixtures"). It reads from the network and
// changes nothing.
package upstream

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/bkuberek/codeatc/internal/discovery"
)

// Where the newest versions are read from.
const (
	ClaudeURL = "https://registry.npmjs.org/@anthropic-ai/claude-code/latest"
	CodexURL  = "https://api.github.com/repos/openai/codex/releases/latest"
)

// OSes are the systems that need a fixture set for each version, in the order the report lists them.
var OSes = []string{"darwin", "linux"}

// Providers are the CLIs the report covers, in the order it lists them.
var Providers = []string{"claude", "codex"}

// Status says how a version stands against the fixtures of one OS.
const (
	StatusTested   = "tested"   // the version has a fixture set on this OS
	StatusNewer    = "newer"    // the version is higher than every set on this OS
	StatusUntested = "untested" // the version is lower than a set on this OS and has none of its own
)

const (
	timeout      = 20 * time.Second
	maxBodyBytes = 1 << 20
)

// Client reads the latest versions. The zero value reads the real sources.
type Client struct {
	HTTP      *http.Client
	ClaudeURL string
	CodexURL  string
}

// Latest returns the newest released version of a provider's CLI.
func (c Client) Latest(ctx context.Context, provider string) (string, error) {
	switch provider {
	case "claude":
		return c.read(ctx, orDefault(c.ClaudeURL, ClaudeURL), "version", "npm")
	case "codex":
		return c.read(ctx, orDefault(c.CodexURL, CodexURL), "tag_name", "GitHub releases")
	}
	return "", fmt.Errorf("unknown provider %q", provider)
}

func orDefault(value, fallback string) string {
	if value != "" {
		return value
	}
	return fallback
}

// releaseTag matches a version, or a release tag that holds only one: 2.1.358, v0.180.0, rust-v0.180.0. A
// pre-release tag (rust-v0.181.0-alpha.1) does not match.
var releaseTag = regexp.MustCompile(`^(?:rust-)?v?(\d+(?:\.\d+)+)$`)

func (c Client) read(ctx context.Context, url, field, source string) (string, error) {
	client := c.HTTP
	if client == nil {
		client = &http.Client{Timeout: timeout}
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "atcd-fixtures-versions")
	resp, err := client.Do(req)
	if err != nil {
		return "", fmt.Errorf("%s: %w", source, err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("%s: %s", source, resp.Status)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxBodyBytes))
	if err != nil {
		return "", fmt.Errorf("%s: %w", source, err)
	}
	var doc map[string]any
	if err := json.Unmarshal(body, &doc); err != nil {
		return "", fmt.Errorf("%s: not JSON: %w", source, err)
	}
	value, _ := doc[field].(string)
	match := releaseTag.FindStringSubmatch(value)
	if match == nil {
		return "", fmt.Errorf("%s: %q is not a release version", source, value)
	}
	return match[1], nil
}

// Compare orders two dotted version numbers: negative when a is lower, zero when they are equal, positive when
// a is higher. Missing parts count as zero.
func Compare(a, b string) int {
	as, bs := strings.Split(a, "."), strings.Split(b, ".")
	for i := 0; i < len(as) || i < len(bs); i++ {
		if d := part(as, i) - part(bs, i); d != 0 {
			return d
		}
	}
	return 0
}

func part(parts []string, i int) int {
	if i >= len(parts) {
		return 0
	}
	n, _ := strconv.Atoi(parts[i])
	return n
}

// Row is one provider on one OS: the newest released version, the versions with fixtures (lowest first), and
// where the first stands against the second.
type Row struct {
	Provider string
	OS       string
	Latest   string
	Tested   []string
	Status   string
}

// Rows builds the report for the providers whose latest version is known, a row for each OS.
func Rows(latest map[string]string, tested []discovery.TestedVersion) []Row {
	var rows []Row
	for _, provider := range Providers {
		version, ok := latest[provider]
		if !ok {
			continue
		}
		for _, os := range OSes {
			row := Row{Provider: provider, OS: os, Latest: version, Status: StatusNewer}
			for _, t := range tested {
				if t.Provider == provider && t.OS == os {
					row.Tested = append(row.Tested, t.Version)
				}
			}
			sort.Slice(row.Tested, func(i, j int) bool { return Compare(row.Tested[i], row.Tested[j]) < 0 })
			for _, v := range row.Tested {
				switch {
				case Compare(v, version) == 0:
					row.Status = StatusTested
				case Compare(v, version) > 0 && row.Status != StatusTested:
					row.Status = StatusUntested
				}
			}
			rows = append(rows, row)
		}
	}
	return rows
}

// ToCertify lists, in report order, the providers whose newest version is higher than every fixture set on some
// OS, each with that version. An untested version below a listed one is never a candidate.
func ToCertify(rows []Row) []string {
	var out []string
	seen := map[string]bool{}
	for _, r := range rows {
		if r.Status != StatusNewer || seen[r.Provider] {
			continue
		}
		seen[r.Provider] = true
		out = append(out, r.Provider+" "+r.Latest)
	}
	return out
}

// Write prints the report: a table, then one line that names what needs certifying.
func Write(w io.Writer, rows []Row) error {
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	_, _ = fmt.Fprintln(tw, "provider\tlatest\tos\ttested\tstatus")
	for _, r := range rows {
		tested := strings.Join(r.Tested, ", ")
		if tested == "" {
			tested = "-"
		}
		_, _ = fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\n", r.Provider, r.Latest, r.OS, tested, r.Status)
	}
	if err := tw.Flush(); err != nil {
		return err
	}
	summary := "nothing newer"
	if newer := ToCertify(rows); len(newer) > 0 {
		summary = "to certify: " + strings.Join(newer, ", ")
	}
	_, err := fmt.Fprintf(w, "\n%s\n", summary)
	return err
}

// Report reads the latest version of each provider and writes the report. A provider whose source fails is
// left out of the table and named in the error, so one broken source does not hide the other.
func Report(ctx context.Context, c Client, tested []discovery.TestedVersion, w io.Writer) error {
	latest := map[string]string{}
	var errs []error
	for _, provider := range Providers {
		version, err := c.Latest(ctx, provider)
		if err != nil {
			errs = append(errs, fmt.Errorf("%s: latest version unavailable: %w", provider, err))
			continue
		}
		latest[provider] = version
	}
	if len(latest) > 0 {
		if err := Write(w, Rows(latest, tested)); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}
