package usage

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/bkuberek/codeatc/internal/protocol"
)

// contentVariables are the Claude Code variables that make it log prompts, responses, tool details and
// content, or raw API bodies. All five are off by default and must stay unset (metrics.md, "Claude Code").
var contentVariables = []string{
	"OTEL_LOG_USER_PROMPTS", "OTEL_LOG_ASSISTANT_RESPONSES", "OTEL_LOG_TOOL_DETAILS", "OTEL_LOG_TOOL_CONTENT",
	"OTEL_LOG_RAW_API_BODIES",
}

// settingsCheckEvery is how often the settings file is read again.
const settingsCheckEvery = 10 * time.Minute

// ContentLoggingEnabled reports which of the content variables a Claude settings file sets to a value other
// than empty, 0 or false. It reads the file's env object and nothing else of the file, and returns only the
// names of the variables, never a value.
func ContentLoggingEnabled(path string) ([]string, error) {
	raw, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var settings struct {
		Env map[string]json.RawMessage `json:"env"`
	}
	if err := json.Unmarshal(raw, &settings); err != nil {
		return nil, err
	}
	var enabled []string
	for _, name := range contentVariables {
		if value, ok := settings.Env[name]; ok && settingEnabled(value) {
			enabled = append(enabled, name)
		}
	}
	return enabled, nil
}

// settingEnabled says whether a value of the env object turns a variable on.
func settingEnabled(raw json.RawMessage) bool {
	var text string
	if err := json.Unmarshal(raw, &text); err != nil {
		var b bool
		if json.Unmarshal(raw, &b) == nil {
			return b
		}
		var n float64
		if json.Unmarshal(raw, &n) == nil {
			return n != 0
		}
		return false
	}
	switch strings.ToLower(strings.TrimSpace(text)) {
	case "", "0", "false":
		return false
	}
	return true
}

// checkSettings raises or clears the machine warning telemetry_content_enabled.
func (c *Collector) checkSettings() {
	h := c.host.Load()
	path := c.settingsPath()
	if h == nil || path == "" {
		return
	}
	enabled, err := ContentLoggingEnabled(path)
	if err != nil {
		c.log().Warn("the Claude settings file could not be checked for content logging", "error", err)
		return
	}
	(*h).SetWarning(protocol.WarnTelemetryContentEnabled, len(enabled) > 0)
	if len(enabled) > 0 {
		c.log().Warn("Claude Code is set to log content; the receiver strips it, but the setting should go", "variables", strconv.Itoa(len(enabled))+" of 5")
	}
}

// watchSettings checks the Claude settings at start and then every ten minutes.
func (c *Collector) watchSettings(ctx context.Context) {
	tick := time.NewTicker(settingsCheckEvery)
	defer tick.Stop()
	for {
		c.checkSettings()
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}
