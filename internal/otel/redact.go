// Copied from RopeShift internal/adapters/otel/otlp.go at a830cb4 (WithoutAccount, dropAccount, keepAttributes).

package otel

import "strings"

// AccountAttribute reports an attribute that names a person or an organization. Claude Code's records carry
// `user.email`, `user.id`, `user.account_id`, `user.account_uuid`, and `organization.id`, and the whole of both
// namespaces is identity, so redaction drops every key in them.
func AccountAttribute(key string) bool {
	return strings.HasPrefix(key, PrefixUser) || strings.HasPrefix(key, PrefixOrganization)
}

// ContentAttribute reports a log attribute that may hold text a person or a tool wrote: the prompt, a tool's
// arguments or output, the last message of an agent, and every attribute whose name ends in _body. Codex logs a
// tool's arguments and an output preview on codex.tool_result whatever its log_user_prompt says. prompt_length
// and success are not content and stay.
func ContentAttribute(key string) bool {
	switch key {
	case AttrPrompt, AttrArguments, AttrOutput, AttrLastAgentMessage:
		return true
	}
	return strings.HasSuffix(key, SuffixBody)
}

// Redact returns a copy of the request with identity and content stripped, as the receiver strips it before it
// aggregates or forwards anything, so that the defense holds even when a CLI setting is wrong (metrics.md,
// "Redaction"):
//
//   - On every signal, every account attribute goes, wherever an attribute list appears: on a resource, a scope,
//     a data point, an exemplar or a log record.
//   - On log records, every content attribute goes, and the body stays only when it is an event name that starts
//     with claude_code. or codex.; otherwise it becomes an empty string.
//
// Nothing else changes. The request it was given is not modified.
func (r Request) Redact() Request {
	body, _ := redactNode(r.Body).(map[string]any)
	if r.Signal == Logs {
		redactLogRecords(body)
	}
	return Request{Signal: r.Signal, Body: body}
}

// redactNode copies a JSON tree, dropping account attributes from every attribute list. In an attribute list
// the node is the list; the list's items are key-value objects.
func redactNode(node any) any {
	switch value := node.(type) {
	case map[string]any:
		out := make(map[string]any, len(value))
		for key, child := range value {
			if key == "attributes" || key == "filteredAttributes" {
				out[key] = keepAttributes(child, AccountAttribute)
				continue
			}
			out[key] = redactNode(child)
		}
		return out
	case []any:
		out := make([]any, len(value))
		for i, child := range value {
			out[i] = redactNode(child)
		}
		return out
	}
	return node
}

// keepAttributes copies an attribute list without the entries whose key the drop function names. A node
// that is not a list is copied as it is.
func keepAttributes(list any, drop func(string) bool) any {
	items, ok := list.([]any)
	if !ok {
		return redactNode(list)
	}
	out := make([]any, 0, len(items))
	for _, item := range items {
		if pair, ok := item.(map[string]any); ok {
			if key, _ := pair["key"].(string); drop(key) {
				continue
			}
		}
		out = append(out, redactNode(item))
	}
	return out
}

// redactLogRecords strips content from every log record of a copied request, in place.
func redactLogRecords(body map[string]any) {
	for _, resource := range list(body[Logs.resourceKey()]) {
		for _, scope := range list(resource[Logs.scopeKey()]) {
			for _, record := range list(scope[Logs.itemKey()]) {
				if attrs, present := record["attributes"]; present {
					record["attributes"] = keepAttributes(attrs, ContentAttribute)
				}
				if _, present := record["body"]; present {
					record["body"] = redactBody(record["body"])
				}
			}
		}
	}
}

// redactBody keeps a log body only when it is an event name of the two providers.
func redactBody(body any) any {
	if text, ok := object(body)["stringValue"].(string); ok && (strings.HasPrefix(text, PrefixClaude) || strings.HasPrefix(text, PrefixCodex)) && !strings.ContainsAny(text, " \n\t") {
		return map[string]any{"stringValue": text}
	}
	return map[string]any{"stringValue": ""}
}
