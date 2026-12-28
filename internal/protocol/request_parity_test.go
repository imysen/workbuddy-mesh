package protocol

import (
	"encoding/json"
	"strings"
	"testing"
)

func projectRequest(t *testing.T, op, body string) fields {
	t.Helper()
	if _, err := ValidateRequest(op, []byte(body)); err != nil {
		t.Fatal("center rejected request:", err)
	}
	raw, err := ChatPayload(op, []byte(body))
	if err != nil {
		t.Fatal("worker rejected request:", err)
	}
	var req fields
	if err := json.Unmarshal(raw, &req); err != nil {
		t.Fatal(err)
	}
	return req
}

func TestResponsesOptionalFieldsAndSingleInput(t *testing.T) {
	req := projectRequest(t, Responses, `{"model":"m","stream":null,"store":true,
	  "previous_response_id":null,"temperature":2.1,"top_p":2,"client_metadata":{"private":true},
	  "reasoning":{"effort":null},"tools":[{"type":"file_search"},{"type":"function","name":"lookup"}],
	  "input":{"content":[{"type":"input_text","text":"hi","annotations":[]}]} }`)
	msg := req["messages"].([]any)[0].(fields)
	if msg["role"] != "user" || msg["content"].([]any)[0].(fields)["text"] != "hi" ||
		req["temperature"] != 2.1 || req["top_p"] != 2.0 || req["store"] != nil ||
		req["client_metadata"] != nil || req["previous_response_id"] != nil || len(req["tools"].([]any)) != 1 {
		t.Fatalf("bad Responses projection: %v", req)
	}
}

func TestChatExtensionsAndStopSequences(t *testing.T) {
	longStop := strings.Repeat("x", 4097)
	req := projectRequest(t, ChatCompletions, `{"model":"m","stop":["","a","b","c","d","`+longStop+`"],
	"seed":42,"frequency_penalty":0.25,"stream_options":{"include_usage":null,"include_obfuscation":false},
	"response_format":{"type":"text","strict":null},"extra_rendering":{"enabled":true},
	"messages":[{"role":"user","name":null,"tool_calls":null,"id":"u",
		"content":[{"type":"text","text":"hello","cache_control":{"type":"ephemeral"}},{"type":"text"},{"type":"text","text":null}]},
		{"role":"assistant","content":null,"refusal":null,"tool_calls":[{"id":"c","index":0,"type":"function",
			"function":{"name":"lookup","arguments":{"id":1},"extra":true}}]},
		{"role":"tool","tool_call_id":"c","content":"ok"}],
	"tools":[{"type":"function","name":"lookup","strict":null,"extra":true},
		{"type":"function","function":{"name":"other","parameters":null,"extra":true},"extra":true}],
	"tool_choice":{"type":"allowed_tools","mode":"required","tools":[{"type":"function","name":"lookup"}]}}`)
	msgs := req["messages"].([]any)
	parts := msgs[0].(fields)["content"].([]any)
	call := msgs[1].(fields)["tool_calls"].([]any)[0].(fields)
	if req["stop"].([]any)[5] != longStop || req["seed"] != 42.0 || req["frequency_penalty"] != 0.25 ||
		req["stream_options"].(fields)["include_usage"] != true || req["extra_rendering"] != nil ||
		parts[1].(fields)["text"] != " " || parts[2].(fields)["text"] != " " ||
		call["function"].(fields)["arguments"] != `{"id":1}` || len(req["tools"].([]any)) != 1 {
		t.Fatal("lost extended Chat options or tool history")
	}
}

func TestResponsesFunctionHistory(t *testing.T) {
	req := projectRequest(t, Responses, `{"model":"m","input":[
		{"role":"assistant","content":[{"type":"refusal","refusal":"declined"}]},
		{"type":"function_call","id":"a","name":"one","arguments":{"n":9007199254740993}},
		{"type":"function_call","call_id":"b","name":"two"},
		{"type":"function_call_output","call_id":"a","output":"ok"},
		{"type":"function_call_output","call_id":"b","output":"ok"}]}`)
	msgs := req["messages"].([]any)
	if msgs[0].(fields)["content"].([]any)[0].(fields)["text"] != "declined" {
		t.Fatal("lost refusal history")
	}
	calls := msgs[1].(fields)["tool_calls"].([]any)
	if calls[0].(fields)["id"] != "a" || calls[0].(fields)["function"].(fields)["arguments"] != `{"n":9007199254740993}` ||
		calls[1].(fields)["function"].(fields)["arguments"] != "{}" {
		t.Fatal("lost call id or arguments", calls)
	}
}

func TestToolSearchObjectHistory(t *testing.T) {
	const prefix = `{"model":"m","input":[{"role":"user","content":"go"},{"type":"tool_search_call","call_id":"s","arguments":`
	args := `{"query":"` + strings.Repeat("x", 65537) + `"}`
	projectRequest(t, Responses, prefix+args+`}]}`)
	if _, err := ValidateRequest(Responses, []byte(prefix+jsonString(args)+`}]}`)); err == nil {
		t.Fatal("string search arguments should follow Manager's serialized limit")
	}
}

func TestTokenBudgetCompatibility(t *testing.T) {
	model := strings.Repeat("alias-", 35) + "gpt-6-sol"
	probe := projectRequest(t, Responses, `{"model":"`+model+`","max_output_tokens":1,"input":"hi"}`)
	if probe["model"] != model || probe["max_tokens"] != 16.0 {
		t.Fatal("GPT probe or long alias", probe)
	}
	for opt, want := range map[string]any{
		`"max_tokens":0`: 0.0, `"max_completion_tokens":-1`: nil,
		`"max_tokens":32,"max_completion_tokens":128`: 32.0,
		`"max_completion_tokens":1.28e5`:              128000.0,
		`"max_tokens":9999999999`:                     1000000.0,
	} {
		req := projectRequest(t, ChatCompletions, `{"model":"m","messages":[{"role":"user","content":"hi"}],`+opt+`}`)
		if req["max_tokens"] != want || req["max_completion_tokens"] != nil {
			t.Fatal(opt, req)
		}
	}
}
