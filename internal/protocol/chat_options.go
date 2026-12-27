package protocol

import (
	"slices"
	"strings"
)

// EffortProfile comes from the domestic model catalog; a missing profile
// means the worker has no basis for changing a client's requested level.
type EffortProfile struct {
	Supported []string
	Default   string
}

// The domestic Chat endpoint accepts a string, including a bare function name.
// CLIProxyAPI can pass either the Responses or Chat form of a named choice.
func normalizeToolChoice(req fields) {
	choice, ok := req["tool_choice"]
	if !ok {
		return
	}
	switch v := choice.(type) {
	case string:
		if !strings.EqualFold(strings.TrimSpace(v), "none") {
			return
		}
	case fields:
		kind, _ := v["type"].(string)
		kind = strings.ToLower(strings.TrimSpace(kind))
		switch kind {
		case "none":
		case "auto", "required":
			req["tool_choice"] = kind
			return
		case "function":
			fn, _ := v["function"].(fields)
			name, _ := fn["name"].(string)
			if name == "" {
				name, _ = v["name"].(string)
			}
			name = strings.TrimSpace(name)
			if name == "" {
				name = "auto"
			}
			req["tool_choice"] = name
			return
		default:
			delete(req, "tool_choice")
			return
		}
	default:
		delete(req, "tool_choice")
		return
	}
	delete(req, "tool_choice")
	delete(req, "tools")
}

func (p EffortProfile) resolve(requested string) string {
	levels := []string{"minimal", "low", "medium", "high", "xhigh", "max"}
	rank := func(s string) int { return slices.Index(levels, strings.ToLower(strings.TrimSpace(s))) }
	want := rank(requested)
	if want < 0 {
		return requested
	}
	best, lowest := -1, len(levels)
	for _, s := range p.Supported {
		n := rank(s)
		if n < 0 {
			continue
		}
		if n == want {
			return requested
		}
		lowest = min(lowest, n)
		if n < want {
			best = max(best, n)
		}
	}
	if best >= 0 {
		return levels[best]
	}
	if lowest < len(levels) {
		return levels[lowest]
	}
	return requested
}

func normalizeReasoning(req fields, catalog map[string]EffortProfile) {
	model := req["model"].(string)
	profile := catalog[model]
	deepseek := strings.HasPrefix(strings.ToLower(model), "deepseek")
	effort, _ := req["reasoning_effort"].(string)
	camel, _ := req["reasoningEffort"].(string)
	if effort == "" {
		effort = camel
	}
	delete(req, "reasoningEffort")
	off := func(s string) bool { return member(strings.ToLower(strings.TrimSpace(s)), "none", "off", "disabled") }
	disabled := off(effort) || off(camel)
	if deepseek {
		thinking, _ := req["thinking"].(fields)
		disabled = disabled || thinking["type"] == "disabled"
		if disabled {
			req["thinking"] = fields{"type": "disabled"}
		} else {
			req["thinking"] = fields{"type": "enabled"}
			if effort == "" {
				effort = profile.Default
			}
			if effort == "" {
				effort = "high"
			}
		}
	}
	if disabled || effort == "" {
		delete(req, "reasoning_effort")
	} else {
		req["reasoning_effort"] = profile.resolve(effort)
	}

	normalizeHistory(req["messages"].([]any), deepseek, disabled)
}

// Normalize roles only after the center has applied its system prompt policy.
func normalizeHistory(messages []any, deepseek, disabled bool) {
	backfill := deepseek && !disabled
	if deepseek && disabled {
		for _, raw := range messages {
			msg := raw.(fields)
			_, hasContent := msg["reasoning_content"]
			r, _ := msg["reasoning"].(string)
			if hasContent || r != "" {
				backfill = true
				break
			}
		}
	}
	for _, raw := range messages {
		msg := raw.(fields)
		if msg["role"] == "developer" {
			msg["role"] = "system"
		}
		if msg["role"] != "assistant" {
			continue
		}
		content, has := msg["reasoning_content"].(string)
		reasoning, _ := msg["reasoning"].(string)
		if backfill && !has {
			content = reasoning
			msg["reasoning_content"] = content
		}
		if reasoning == "" {
			if content != "" {
				msg["reasoning"] = content
			} else if backfill {
				msg["reasoning"] = " "
			}
		}
	}
}
