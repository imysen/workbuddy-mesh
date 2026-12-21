package center

import (
	"bytes"
	"encoding/json"
	"regexp"
	"strings"
	p "workbuddymesh/internal/protocol"
)

type promptFields map[string]json.RawMessage

func promptText(v json.RawMessage) string {
	var text string
	_ = json.Unmarshal(v, &text)
	return text
}
func instruction(text string) promptFields {
	return promptFields{"role": json.RawMessage(`"system"`), "content": json.RawMessage(jsonText(text))}
}

// Keep the Worker wire format unchanged. Validate duplicate keys before
// converting Responses instructions to a normal system message.
func parseClientRequest(op string, raw []byte) (p.Request, []byte, error) {
	req, err := p.ValidateRequest(op, raw)
	if err == nil || op != p.Responses || len(raw) > p.MaxRequestBytes {
		return req, raw, err
	}
	var body promptFields
	if p.Decode(raw, &body) != nil || len(body["instructions"]) == 0 || body["instructions"][0] != '"' {
		return req, raw, err
	}
	items, ok := promptItems(body["input"])
	if !ok {
		return req, raw, err
	}
	if text := promptText(body["instructions"]); text != "" {
		body["input"] = json.RawMessage(jsonText(append([]promptFields{instruction(text)}, items...)))
	}
	delete(body, "instructions")
	raw = []byte(jsonText(body))
	req, err = p.ValidateRequest(op, raw)
	return req, raw, err
}
func promptItems(raw json.RawMessage) ([]promptFields, bool) {
	if len(raw) > 0 && raw[0] == '"' && promptText(raw) != "" {
		return []promptFields{{"role": json.RawMessage(`"user"`), "content": raw}}, true
	}
	var items []promptFields
	err := json.Unmarshal(raw, &items)
	return items, err == nil && len(items) > 0
}

var identityStart = regexp.MustCompile(`^(\s*)You are[ \t]+[^\r\n]*?(?:[.!?。！？](?:[ \t]|$)|\r?\n|$)`)

func replaceOpening(m promptFields, line string) {
	replace := func(raw json.RawMessage) json.RawMessage {
		text := promptText(raw)
		loc := identityStart.FindStringSubmatchIndex(text)
		if loc == nil {
			return raw
		}
		end := loc[1]
		for end > 0 && strings.ContainsRune(" \r\n\t", rune(text[end-1])) {
			end--
		}
		return json.RawMessage(jsonText(text[:loc[3]] + line + text[end:]))
	}
	content := m["content"]
	if content[0] == '"' {
		m["content"] = replace(content)
		return
	}
	var parts []promptFields
	if json.Unmarshal(content, &parts) == nil && len(parts) > 0 {
		parts[0]["text"] = replace(parts[0]["text"])
		m["content"] = json.RawMessage(jsonText(parts))
	}
}

// Each user message starts a turn. Never send a tool result whose call was
// discarded, even for clients that interleave user messages with tool calls.
func historyCut(items []promptFields, turns int) int {
	if turns == 0 {
		return 0
	}
	cut := 0
	for i := len(items) - 1; i >= 0; i-- {
		if promptText(items[i]["role"]) == "user" {
			turns--
			if turns == 0 {
				cut = i
				break
			}
		}
	}
	return cut
}
func (v requestPolicy) apply(op string, raw []byte) ([]byte, error) {
	if v.Mode == "passthrough" && !v.ReplaceIdentity && !v.StripNames && v.History == 0 {
		return raw, nil
	}
	var body promptFields
	if json.Unmarshal(raw, &body) != nil {
		return nil, p.ErrInvalidRequest
	}
	field := "messages"
	if op == p.Responses {
		field = "input"
	}
	items, ok := promptItems(body[field])
	if !ok {
		return nil, p.ErrInvalidRequest
	}
	cut := historyCut(items, v.History)
	kept := make([]promptFields, 0, len(items)+1)
	calls := map[string]bool{}
	firstSystem := true
	insert := 0
	for i, m := range items {
		role := promptText(m["role"])
		if role == "system" {
			if v.Mode == "replace" {
				continue
			}
			if firstSystem && v.ReplaceIdentity {
				replaceOpening(m, v.Identity)
			}
			firstSystem = false
		} else if role != "developer" && i < cut {
			continue
		}
		if cut > 0 {
			if role == "assistant" && m["tool_calls"] != nil {
				var list []promptFields
				if json.Unmarshal(m["tool_calls"], &list) != nil {
					return nil, p.ErrInvalidRequest
				}
				for _, c := range list {
					calls[promptText(c["id"])] = true
				}
			}
			switch promptText(m["type"]) {
			case "function_call":
				calls[promptText(m["call_id"])] = true
			case "function_call_output":
				if !calls[promptText(m["call_id"])] {
					return nil, p.ErrInvalidRequest
				}
			}
			if role == "tool" && !calls[promptText(m["tool_call_id"])] {
				return nil, p.ErrInvalidRequest
			}
		}
		if v.StripNames && op == p.ChatCompletions && role != "tool" {
			delete(m, "name")
		}
		if len(kept) == insert && (role == "system" || role == "developer") {
			insert++
		}
		kept = append(kept, m)
	}
	if v.Mode != "passthrough" {
		if v.Mode == "replace" {
			insert = 0
		}
		kept = append(kept, nil)
		copy(kept[insert+1:], kept[insert:])
		kept[insert] = instruction(v.Prompt)
	}
	body[field] = json.RawMessage(jsonText(kept))
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(body); err != nil {
		return nil, err
	}
	out := bytes.TrimSpace(buf.Bytes())
	_, err := p.ValidateRequest(op, out)
	return out, err
}
