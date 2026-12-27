package protocol

import (
	"encoding/json"
	"regexp"
	"strconv"
	"strings"
)

// The Chat backend has one flat function list. Codex dispatches by the pair
// (namespace, name). Build the same mapping in declaration order in both directions.
type responseFunction struct{ namespace, name string }
type responseTools struct {
	tools   []any
	custom  map[string]bool
	search  string
	forward map[responseFunction]string
	reverse map[string]responseFunction
	next    map[string]int
}

// A nil receiver validates the same declarations without retaining the schemas.
func (b *responseTools) walk(data json.RawMessage, ns string, discovery, loaded bool) bool {
	tools, ok := objects(data, true)
	if !ok {
		return false
	}
	if !loaded && ns == "" {
		for _, tool := range tools {
			if text(tool["type"]) == "tool_search" {
				discovery = true
				break
			}
		}
	}
	for _, tool := range tools {
		if discovery && !loaded && string(tool["defer_loading"]) == "true" && text(tool["type"]) != "tool_search" {
			continue
		}
		switch text(tool["type"]) {
		case "web_search", "web_search_preview", "image_generation":
			// Hosted declarations can coexist with local functions, but have no Chat executor.
			continue
		case "namespace":
			name := strings.TrimSpace(text(tool["name"]))
			if name == "" {
				return false
			}
			if ns != "" {
				name = ns + "." + name
			}
			children := tool["tools"]
			if children == nil {
				children = tool["children"]
			}
			if children == nil {
				children = tool["functions"]
			}
			if !b.walk(children, name, discovery, loaded) {
				return false
			}
			continue
		case "tool_search":
			if text(tool["execution"]) != "client" {
				return false
			}
			b.enableSearch(tool)
			continue
		case "", "function", "custom":
		default:
			return false
		}
		custom := text(tool["type"]) == "custom"
		if inner := tool["function"]; inner != nil {
			var fn object
			if json.Unmarshal(inner, &fn) != nil {
				return false
			}
			tool = fn
		}
		name := strings.TrimSpace(text(tool["name"]))
		if name == "" {
			return false
		}
		schema := tool["parameters"]
		if schema == nil || string(schema) == "null" {
			schema = tool["input_schema"]
		}
		if schema != nil && schema[0] != '{' && string(schema) != "null" {
			return false
		}
		if b == nil {
			continue
		}
		id := responseFunction{ns, name}
		if _, dup := b.forward[id]; dup {
			continue
		}
		fn := fields{"name": b.register(id)}
		if desc := text(tool["description"]); desc != "" {
			fn["description"] = desc
		}
		if custom {
			if b.custom == nil {
				b.custom = map[string]bool{}
			}
			b.custom[fn["name"].(string)] = true
			schema = json.RawMessage(`{"type":"object","properties":{"input":{"type":"string"}},"required":["input"],"additionalProperties":false}`)
		}
		if schema == nil || string(schema) == "null" {
			schema = json.RawMessage(`{"type":"object","properties":{}}`)
		}
		var params fields
		dec := json.NewDecoder(strings.NewReader(string(schema)))
		dec.UseNumber()
		if dec.Decode(&params) != nil {
			return false
		}
		fn["parameters"] = params
		if strict := tool["strict"]; member(string(strict), "false", "true") {
			fn["strict"] = strict
		}
		b.tools = append(b.tools, fields{"type": "function", "function": fn})
	}
	return true
}

var invalidFunctionChars = regexp.MustCompile(`[^a-zA-Z0-9_-]+`)

func chatFunctionName(name string) string {
	name = strings.Trim(invalidFunctionChars.ReplaceAllString(name, "_"), "_")
	if name == "" {
		return "tool"
	}
	return name[:min(len(name), 64)]
}

func (b *responseTools) register(id responseFunction) string {
	if b.forward == nil {
		b.forward = make(map[responseFunction]string)
		b.reverse = make(map[string]responseFunction)
		b.next = make(map[string]int)
	}
	base := chatFunctionName(id.name)
	if _, used := b.reverse[base]; used && id.namespace != "" {
		base = chatFunctionName(strings.ReplaceAll(id.namespace, ".", "__") + "__" + id.name)
	}
	alias := base
	for n := max(2, b.next[base]); ; n++ {
		if _, used := b.reverse[alias]; !used {
			break
		}
		suffix := "_" + strconv.Itoa(n)
		alias = base[:min(len(base), 64-len(suffix))] + suffix
		b.next[base] = n + 1
	}
	b.forward[id] = alias
	b.reverse[alias] = id
	return alias
}

func (b *responseTools) outbound(item fields) string {
	name, _ := item["name"].(string)
	ns, _ := item["namespace"].(string)
	if alias, ok := b.forward[responseFunction{ns, name}]; ok {
		return alias
	}
	return name
}

func (b *responseTools) restore(name string) responseFunction {
	name = strings.TrimSpace(name)
	if id, ok := b.reverse[name]; ok {
		return id
	}
	// Some models prepend the group even when the declared Chat name was bare.
	for _, sep := range []string{"::", "__"} {
		for pos := 0; pos < len(name); {
			i := strings.Index(name[pos:], sep)
			if i < 0 {
				break
			}
			pos += i + len(sep)
			id := responseFunction{name[:pos-len(sep)], name[pos:]}
			if _, ok := b.forward[id]; ok {
				return id
			}
		}
	}
	return responseFunction{name: name}
}

// Match Manager's _split_tool_output / flush_tool_group. The upstream
// validates the entire parallel call group before accepting a user message.
func liftToolImages(messages []any) []any {
	var out, images []any
	flush := func() {
		if len(images) != 0 {
			out = append(out, fields{"role": "user", "content": images})
			images = nil
		}
	}
	for _, raw := range messages {
		m := raw.(fields)
		if m["role"] != "tool" {
			flush()
		} else {
			m["content"] = splitToolOutput(m["content"], &images)
		}
		out = append(out, m)
	}
	flush()
	return out
}

func splitToolOutput(raw any, images *[]any) string {
	switch v := raw.(type) {
	case string:
		return v
	case nil:
		return ""
	case []any:
		// Keep JSON arrays that are not content blocks intact. Never
		// serialize images into a text prompt if another part is unfamiliar.
		before := len(*images)
		var text strings.Builder
		plainJSON := false
		for _, part := range v {
			obj, _ := part.(fields)
			if obj["type"] == "image_url" {
				if ref, ok := obj["image_url"].(fields); ok && ref["url"] != nil {
					*images = append(*images, part)
					continue
				}
			}
			if s, ok := obj["text"].(string); ok {
				text.WriteString(s)
			} else {
				plainJSON = true
				text.WriteString(jsonString(part))
			}
		}
		if plainJSON && len(*images) == before {
			return jsonString(v)
		}
		if text.Len() == 0 && len(*images) > before {
			return "[图片]"
		}
		return text.String()
	default:
		return jsonString(raw)
	}
}
