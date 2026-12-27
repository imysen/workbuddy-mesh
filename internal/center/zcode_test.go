package center

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	p "workbuddymesh/internal/protocol"
)

// Synthetic ZCode -> CLIProxyAPI trace: 55 definitions, 60 calls in 137 messages.
func TestZCodeToolImages(t *testing.T) {
	type obj = map[string]any
	var messages, tools []obj
	for i := 0; i < 55; i++ {
		tools = append(tools, obj{"type": "function", "function": obj{"name": fmt.Sprintf("read%d", i), "description": "read", "parameters": obj{"type": "object"}}})
	}
	for i := 0; i < 3; i++ {
		messages = append(messages, obj{"role": "system", "content": "instructions"})
	}
	text := []obj{{"type": "text", "text": "hello"}}
	for i := 0; i < 57; i++ {
		if i%3 == 0 && i < 51 {
			messages = append(messages, obj{"role": "user", "content": text})
		}
		count := 1
		if i == 56 {
			count = 4
		}
		var calls, results []obj
		for j := 0; j < count; j++ {
			id := fmt.Sprintf("call_%d_%d", i, j)
			calls = append(calls, obj{"type": "function", "id": id, "function": obj{"name": "read0", "arguments": "{}"}})
			result := obj{"role": "tool", "tool_call_id": id, "content": "ok"}
			if count == 4 {
				result["content"] = []obj{{"type": "image_url", "image_url": obj{"url": "data:image/png;base64," + strings.Repeat("A", 260000)}}}
			}
			results = append(results, result)
		}
		msg := obj{"role": "assistant", "reasoning_content": "thought", "tool_calls": calls}
		if i >= 29 {
			msg["content"] = text
		}
		messages = append(messages, msg)
		messages = append(messages, results...)
	}
	body := obj{"model": "glm-5.4", "max_tokens": 131072, "reasoning_effort": "high", "tools": tools, "tool_choice": "auto", "stream": true, "stream_options": obj{"include_usage": true}, "messages": messages}
	raw, err := json.Marshal(body)
	if err != nil || len(messages) != 137 {
		t.Fatal("fixture", err, len(messages))
	}
	_, raw, err = parseClientRequest(p.ChatCompletions, raw)
	if err != nil {
		t.Fatal("center", err)
	}
	raw, err = (requestPolicy{Mode: "passthrough"}).apply(p.ChatCompletions, raw)
	if err != nil {
		t.Fatal("policy", err)
	}
	out, err := p.ChatPayload(p.ChatCompletions, raw)
	if err != nil {
		t.Fatal("worker", err)
	}
	var sent struct{ Messages, Tools []obj }
	if err = json.Unmarshal(out, &sent); err != nil || len(sent.Messages) != 138 || len(sent.Tools) != 55 {
		t.Fatal("outbound", err, len(sent.Messages), len(sent.Tools))
	}
	for i, m := range sent.Messages[133:137] {
		if m["role"] != "tool" || m["content"] != "[图片]" || m["tool_call_id"] != fmt.Sprintf("call_56_%d", i) {
			t.Fatal("tool group broken", i)
		}
	}
	last := sent.Messages[137]
	if last["role"] != "user" || len(last["content"].([]any)) != 4 || strings.Count(string(out), "data:image/png;base64,") != 4 {
		t.Fatal("images lost or duplicated")
	}
}
