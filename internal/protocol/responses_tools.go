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
	tools   []fields
	forward map[responseFunction]string
	reverse map[string]responseFunction
	next    map[string]int
}

// A nil receiver validates the same declarations without retaining the schemas.
func (b *responseTools) walk(data json.RawMessage, ns string) bool {
	tools, ok := objects(data, true)
	if !ok {
		return false
	}
	for _, tool := range tools {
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
			if !b.walk(children, name) {
				return false
			}
			continue
		case "", "function":
		default:
			return false
		}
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
		if schema == nil || string(schema) == "null" {
			schema = json.RawMessage(`{"type":"object","properties":{}}`)
		}
		fn["parameters"] = schema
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

func responseToolOutput(raw any) string {
	switch v := raw.(type) {
	case string:
		return v
	case nil:
		return ""
	case []any:
		var text strings.Builder
		for _, part := range v {
			obj, _ := part.(fields)
			s, _ := obj["text"].(string)
			text.WriteString(s)
		}
		return text.String()
	default:
		data, _ := json.Marshal(raw)
		return string(data)
	}
}
