package protocol

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
)

func TestResponsesCodexFields(t *testing.T) {
	for _, option := range []string{
		`"include":["reasoning.encrypted_content"]`, `"client_metadata":{"source":"fixture"}`,
		`"prompt_cache_key":"fixture"`, `"reasoning":{"effort":"high","summary":"auto"}`,
		`"tool_choice":"auto"`, `"parallel_tool_calls":true`,
		`"client_metadata":null,"reasoning":null,"prompt_cache_key":null`,
		`"tools":[{"type":"web_search"},{"type":"image_generation"}]`,
		`"tools":[{"type":"namespace","name":"group","tools":[{"type":"function","name":"read"}]}]`,
	} {
		raw, err := ChatPayload(Responses, []byte(`{"model":"m","input":"x",`+option+"}"))
		if err != nil {
			t.Errorf("%s: %v", option, err)
			continue
		}
		for _, excluded := range []string{"client_metadata", `"include":`, `"reasoning":`, `"prompt_cache_key":null`, "web_search", "image_generation", "namespace"} {
			if strings.Contains(string(raw), excluded) {
				t.Errorf("untranslated %s", excluded)
			}
		}
	}
}

func TestResponsesNamedChoiceAndRestoration(t *testing.T) {
	const req = `{"model":"m","input":[{"role":"user","content":"test"},
 {"type":"reasoning","id":"rs","encrypted_content":"private","summary":[]},
 {"type":"message","role":"assistant","phase":"commentary","id":"msg","status":"completed","content":[{"type":"output_text","text":"test","annotations":[]}]},
 {"type":"function_call","namespace":"b","name":"lookup","call_id":"call","arguments":"{}","id":"fc","status":"completed"},
 {"type":"function_call_output","call_id":"call","output":[{"type":"input_text","text":"ok"}]}],
 "tool_choice":{"type":"function","name":"lookup","namespace":"b"},
 "tools":[{"type":"namespace","name":"a","children":[{"name":"lookup","input_schema":{"type":"object"}}]},
 {"type":"namespace","name":"b","functions":[{"type":"function","function":{"name":"lookup","strict":true}}]}]}`
	payload, err := ChatPayload(Responses, []byte(req))
	if err != nil {
		t.Fatal(err)
	}
	var chat fields
	if err = json.Unmarshal(payload, &chat); err != nil {
		t.Fatal(err)
	}
	msgs := chat["messages"].([]any)
	tools := chat["tools"].([]any)
	alias := tools[1].(fields)["function"].(fields)["name"]
	if alias == "lookup" || chat["tool_choice"] != alias || len(msgs) != 4 || msgs[2].(fields)["tool_calls"].([]any)[0].(fields)["function"].(fields)["name"] != alias || msgs[3].(fields)["content"] != "ok" || strings.Contains(string(payload), "private") || strings.Contains(string(payload), "annotations") {
		t.Fatal("lost selection or replayed client metadata")
	}
	for _, name := range []string{alias.(string), "b::lookup", "b__lookup", "lookup"} {
		want := "b"
		if name == "lookup" {
			want = "a"
		}
		event := `data: {"choices":[{"delta":{"tool_calls":[{"id":"call","index":0,"function":{"name":"` + name + `","arguments":"{}"}}]},"finish_reason":"tool_calls"}]}

data: [DONE]

`
		upstream := &http.Response{Header: http.Header{"Content-Type": {"text/event-stream"}}, Body: io.NopCloser(strings.NewReader(event))}
		reply, err := ConvertChat(t.Context(), upstream, ExecutionRequest{Operation: Responses, Payload: []byte(req)})
		if err != nil {
			t.Fatal(err)
		}
		var result struct {
			Output []struct{ Name, Namespace string }
		}
		err = json.NewDecoder(reply.Body).Decode(&result)
		reply.Body.Close()
		if err != nil || len(result.Output) != 1 || result.Output[0].Name != "lookup" || result.Output[0].Namespace != want {
			t.Fatalf("bad restoration for %s: %+v %v", name, result, err)
		}
	}
}
