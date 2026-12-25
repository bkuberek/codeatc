// Package jira reads Jira Cloud and Data Center issues without changing them.
package jira

import (
	"encoding/json"
	"errors"
	"net/url"
	"path/filepath"
	"strings"

	"github.com/bkuberek/codeatc/internal/protocol"
)

var projectPattern = protocol.JiraProjectPattern
var issuePattern = protocol.JiraIssuePattern

// Config names a machine-local credential and the API base it is bound to.
type Config struct {
	URL        string            `json:"url"`
	TokenFile  string            `json:"token_file"`
	Deployment string            `json:"deployment"`
	StateMap   map[string]string `json:"state_map,omitempty"`
}

// ParseConfig checks the Jira-specific configuration, including state overrides.
func ParseConfig(project string, raw json.RawMessage) (Config, error) {
	var c Config
	dec := json.NewDecoder(strings.NewReader(string(raw)))
	dec.DisallowUnknownFields()
	if len(raw) > protocol.MaxTrackerConfig || dec.Decode(&c) != nil {
		return c, errors.New("tracker_config: invalid Jira configuration")
	}
	if err := c.Validate(project); err != nil {
		return c, err
	}
	return c, nil
}

// Validate refuses unsafe references and fields before a credential can be read.
func (c Config) Validate(project string) error {
	if !projectPattern.MatchString(project) {
		return errors.New("tracker_ref: Jira needs an uppercase project key")
	}
	if !validBase(c.URL) {
		return errors.New("tracker_config.url: Jira needs an HTTPS API base without credentials, query or fragment")
	}
	if !filepath.IsAbs(c.TokenFile) || filepath.Clean(c.TokenFile) != c.TokenFile || strings.ContainsAny(c.TokenFile, "\r\n\x00") {
		return errors.New("tracker_config.token_file: Jira needs an absolute machine-local path")
	}
	if c.Deployment != "cloud" && c.Deployment != "data_center" {
		return errors.New("tracker_config.deployment: use cloud or data_center")
	}
	return (protocol.TrackerConfig{StateMap: c.StateMap}).Validate(protocol.TrackerBeads)
}

func validBase(raw string) bool {
	u, err := url.Parse(raw)
	return err == nil && u.Scheme == "https" && u.Hostname() != "" && u.User == nil && u.RawQuery == "" && u.Fragment == "" && !u.ForceQuery && !strings.HasSuffix(raw, "/") && u.Opaque == "" && u.RawPath == "" && !strings.Contains(u.Path, "..")
}
