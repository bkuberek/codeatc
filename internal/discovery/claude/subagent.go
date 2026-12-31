package claude

import (
	"encoding/json"
	"errors"
)

// SubagentMeta is what atcd reads of a subagent's sidecar, <sessionId>/subagents/agent-<hex>.meta.json
// (session-discovery.md, "Subagents"): its agent type, its one-line task and whether it finished. Every other key is
// ignored.
type SubagentMeta struct {
	AgentType   string `json:"agentType"`
	Description string `json:"description"`
	Finished    bool   `json:"finished"`
}

// ParseSubagentMeta reads a sidecar. A sidecar that is not a JSON object is an error.
func ParseSubagentMeta(data []byte) (SubagentMeta, error) {
	var m SubagentMeta
	if len(data) == 0 || data[0] != '{' {
		return m, errors.New("claude: subagent sidecar is not an object")
	}
	if err := json.Unmarshal(data, &m); err != nil {
		return SubagentMeta{}, err
	}
	return m, nil
}
