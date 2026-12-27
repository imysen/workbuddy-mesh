package protocol

import "encoding/json"

func jsonString(v any) string { b, _ := json.Marshal(v); return string(b) }

// A client search is an ordinary Chat function. Use a separate internal
// identity so a real function named tool_search cannot steal its result.
func (b *responseTools) enableSearch(t object) {
	if b == nil || b.search != "" {
		return
	}
	b.search = b.register(responseFunction{"\x00", "tool_search"})
	params := fields{"type": "object", "properties": fields{"query": fields{"type": "string"}, "limit": fields{"type": "number"}}, "required": []string{"query"}}
	if raw := t["parameters"]; len(raw) > 0 && raw[0] == '{' {
		params = nil
		_ = json.Unmarshal(raw, &params)
	}
	desc := text(t["description"])
	if desc == "" {
		desc = "Search for additional tools to load for the next model call. The client executes this search."
	}
	b.tools = append(b.tools, fields{"type": "function", "function": fields{"name": b.search, "description": desc, "parameters": params}})
}

func (b *responseTools) choiceName(choice fields, op string) string {
	kind, _ := choice["type"].(string)
	if kind == "tool_search" {
		return b.search
	}
	if kind != "function" && kind != "custom" && kind != "" {
		return ""
	}
	ns, _ := choice["namespace"].(string)
	name, _ := choice["name"].(string)
	if fn, ok := choice[kind].(fields); ok {
		name, _ = fn["name"].(string)
	}
	if op == ChatCompletions {
		if ns != "" || kind == "custom" {
			return ""
		}
		return name
	}
	alias := b.forward[responseFunction{ns, name}]
	if b.custom[alias] != (kind == "custom") {
		return ""
	}
	return alias
}

// WorkBuddy Manager responses.py: filter declarations before lowering the
// choice to Chat's string. Never silently widen an empty or unknown selection.
func (b *responseTools) applyChoice(req fields, op string) error {
	choice, ok := req["tool_choice"].(fields)
	if !ok {
		return nil
	}
	switch choice["type"] {
	case "allowed_tools":
		if nested, ok := choice["allowed_tools"].(fields); ok {
			choice = nested
		}
		mode, _ := choice["mode"].(string)
		if mode == "" {
			mode = "auto"
		}
		if !member(mode, "auto", "required", "none") {
			return ErrInvalidRequest
		}
		req["tool_choice"] = mode
		allow := map[string]bool{}
		list, ok := choice["tools"].([]any)
		if !ok {
			return ErrInvalidRequest
		}
		for _, v := range list {
			x, _ := v.(fields)
			if name := b.choiceName(x, op); name != "" {
				allow[name] = true
			}
		}
		var filtered []any
		tools, _ := req["tools"].([]any)
		for _, raw := range tools {
			fn := raw.(fields)["function"].(fields)
			if allow[fn["name"].(string)] {
				filtered = append(filtered, raw)
			}
		}
		if len(filtered) == 0 {
			if mode == "required" {
				return ErrInvalidRequest
			}
			delete(req, "tools")
			delete(req, "tool_choice")
		} else {
			req["tools"] = filtered
		}
	case "function", "custom", "tool_search":
		if op == Responses {
			alias := b.choiceName(choice, op)
			if alias == "" && choice["type"] == "function" {
				return nil
			}
			if alias == "" {
				return ErrInvalidRequest
			}
			req["tool_choice"] = alias
		}
	}
	return nil
}
