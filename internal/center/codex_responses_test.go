package center

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"

	p "workbuddymesh/internal/protocol"
)

func TestCodexResponsesNamespaceRoundTrip(t *testing.T) {
	type obj = map[string]any
	var tools []obj
	for i := range 7 {
		tools = append(tools, obj{"type": "function", "name": fmt.Sprintf("plain%d", i)})
	}
	// Same function in every group: the model must be able to select the last one.
	for i := range 16 {
		group := fmt.Sprintf("group%d", i)
		fn := obj{"type": "function", "name": "lookup", "description": group, "parameters": obj{"type": "object"}}
		tools = append(tools, obj{"type": "namespace", "name": group, "tools": []obj{fn}})
	}
	tools = append(tools, obj{"type": "web_search"}, obj{"type": "image_generation"})
	user := obj{"role": "user", "content": []obj{{"type": "input_text", "text": "fixture"}}}
	request := obj{
		"model": "glm-test", "stream": true, "instructions": "test", "input": []obj{user}, "tools": tools,
		"include": []string{"reasoning.encrypted_content"}, "parallel_tool_calls": true,
		"reasoning": obj{"effort": "high"}, "tool_choice": "auto", "prompt_cache_key": "fixture-key",
		"client_metadata": obj{"tag": "local-only"},
	}
	convert := func() ([]byte, []byte) {
		t.Helper()
		_, raw, err := parseClientRequest(p.Responses, []byte(jsonText(request)))
		if err != nil {
			t.Fatal("center parse:", err)
		}
		payload, err := (requestPolicy{Mode: "append", Prompt: "extra", History: 1}).apply(p.Responses, raw)
		if err != nil {
			t.Fatal("center policy:", err)
		}
		chat, err := p.ChatPayload(p.Responses, payload)
		if err != nil {
			t.Fatal("worker conversion:", err)
		}
		return payload, chat
	}
	payload, chat := convert()
	var out struct {
		Tools []struct {
			Function struct{ Name, Description string }
		}
		Parallel bool   `json:"parallel_tool_calls"`
		Choice   string `json:"tool_choice"`
		Effort   string `json:"reasoning_effort"`
		Cache    string `json:"prompt_cache_key"`
	}
	if err := json.Unmarshal(chat, &out); err != nil {
		t.Fatal(err)
	}
	if !out.Parallel || out.Choice != "auto" || out.Effort != "high" || out.Cache != "fixture-key" ||
		bytes.Contains(chat, []byte(`"include":`)) || bytes.Contains(chat, []byte("local-only")) {
		t.Fatal("wrong upstream options")
	}
	seen := map[string]bool{}
	target := ""
	for _, tool := range out.Tools {
		name := tool.Function.Name
		if name == "" || seen[name] {
			t.Fatal("empty or duplicate Chat function name")
		}
		seen[name] = true
		if tool.Function.Description == "group15" {
			target = name
		}
	}
	if len(seen) != 23 || target == "" {
		t.Fatal("lost functions or forwarded hosted tools")
	}

	chunks := fmt.Sprintf(`data: {"choices":[{"delta":{"tool_calls":[{"index":0,"id":"c1","type":"function","function":{"name":%q,"arguments":"{}"}}]},"finish_reason":"tool_calls"}]}

data: [DONE]

`, target)
	upstream := &http.Response{Header: http.Header{"Content-Type": {"text/event-stream"}}, Body: io.NopCloser(strings.NewReader(chunks))}
	resp, err := p.ConvertChat(t.Context(), upstream, p.ExecutionRequest{ExecutionID: "test", Operation: p.Responses, Payload: payload})
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var call obj
	var stages []string
	_, err = p.RelaySSE(p.Responses, resp.Body, func(frame []byte) error {
		_, data, _ := bytes.Cut(frame, []byte("data: "))
		var event struct {
			Type     string
			Item     obj
			Response struct{ Output []obj }
		}
		if err := json.Unmarshal(data, &event); err != nil {
			return err
		}
		item := event.Item
		switch event.Type {
		case "response.output_item.added", "response.output_item.done":
		case "response.completed":
			if len(event.Response.Output) != 1 {
				return fmt.Errorf("expected one call")
			}
			call = event.Response.Output[0]
			item = call
		default:
			return nil
		}
		if item["type"] != "function_call" || item["namespace"] != "group15" || item["name"] != "lookup" || item["call_id"] != "c1" {
			return fmt.Errorf("incorrect tool identity at %s", event.Type)
		}
		stages = append(stages, event.Type)
		return nil
	})
	if err != nil || strings.Join(stages, ",") != "response.output_item.added,response.output_item.done,response.completed" {
		t.Fatal("tool events:", stages, err)
	}
	request["input"] = []obj{user, call, {"type": "function_call_output", "call_id": "c1", "output": "ok"}}
	_, next := convert()
	var history struct {
		Messages []struct {
			Role  string
			Calls []struct {
				ID       string
				Function struct{ Name, Arguments string }
			} `json:"tool_calls"`
			Ref     string `json:"tool_call_id"`
			Content any
		}
	}
	if err := json.Unmarshal(next, &history); err != nil || len(history.Messages) < 2 {
		t.Fatal("missing tool history", err)
	}
	msgs := history.Messages
	assistant, result := msgs[len(msgs)-2], msgs[len(msgs)-1]
	if assistant.Role != "assistant" || len(assistant.Calls) != 1 || assistant.Calls[0].ID != "c1" ||
		assistant.Calls[0].Function.Name != target || assistant.Calls[0].Function.Arguments != "{}" ||
		result.Role != "tool" || result.Ref != "c1" || result.Content != "ok" {
		t.Fatal("tool call/result mismatch on replay")
	}
}
