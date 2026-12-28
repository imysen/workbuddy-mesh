package protocol

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestCodexChatRoundTrip(t *testing.T) {
	const body = `{"model":"deepseek-v4.1-flash","stream":true,
		"messages":[{"role":"developer","content":"instructions"},{"role":"user","content":"test"},
			{"role":"assistant","content":null,"reasoning_content":"fixture",
			"tool_calls":[{"id":"c","type":"function","function":{"name":"lookup","arguments":"{}"}}]},
			{"role":"tool","tool_call_id":"c","content":"done"}],
		"tools":[{"type":"function","function":{"name":"lookup","parameters":{"type":"object"}}}],
		"tool_choice":"auto","parallel_tool_calls":true,"reasoning_effort":"high","stream_options":{"include_usage":true}}`
	raw, err := ChatPayload(ChatCompletions, []byte(body))
	if err != nil {
		t.Fatal(err)
	}
	var out fields
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatal(err)
	}
	msg := out["messages"].([]any)
	if out["tool_choice"] != "auto" || out["parallel_tool_calls"] != true || out["reasoning_effort"] != "high" ||
		out["stream_options"].(fields)["include_usage"] != true || out["thinking"].(fields)["type"] != "enabled" ||
		msg[0].(fields)["role"] != "system" || msg[2].(fields)["reasoning_content"] != "fixture" ||
		msg[3].(fields)["tool_call_id"] != "c" || len(out["tools"].([]any)) != 1 {
		t.Fatalf("lost Codex options or tool history: %s", raw)
	}
}

func TestClientGenerationOptions(t *testing.T) {
	body := `{"model":"m","messages":[{"role":"user","content":"x"}],`
	opts := `"max_tokens":64,"top_p":0.4,"stop":["DONE"],"response_format":{"type":"json_object"}`
	got, err := ChatPayload(ChatCompletions, []byte(body+opts+"}"))
	if err != nil || !strings.Contains(string(got), `"max_tokens":64`) || !strings.Contains(string(got), `"stop":["DONE"]`) {
		t.Fatal(string(got), err)
	}
	for _, invalid := range []string{`"max_tokens":{}`, `"max_completion_tokens":[]`, `"top_p":"2"`, `"stop":[2]`, `"response_format":{"type":"text","upstream":"x"}`,
		`"parallel_tool_calls":"true"`, `"stream_options":{"include_usage":1}`, `"reasoning_effort":{}`,
		`"tool_choice":"auto","tool_choice":"none"`, `"authorization":"x"`, `"nodeId":"x"`, `"upstream":"x"`} {
		if _, err := ChatPayload(ChatCompletions, []byte(body+invalid+"}")); err == nil {
			t.Fatal(invalid)
		}
	}
	got, err = ChatPayload(Responses, []byte(`{"model":"m","input":"x","max_output_tokens":100}`))
	if err != nil || !strings.Contains(string(got), `"max_tokens":100`) || strings.Contains(string(got), "max_output_tokens") {
		t.Fatal(string(got), err)
	}
}

func TestToolChoiceAndStreamOptions(t *testing.T) {
	const base = `{"model":"m","messages":[{"role":"user","content":"test"}],
		"tools":[{"type":"function","function":{"name":"lookup"}}],
		"parallel_tool_calls":false,"stream_options":{"include_usage":false},
		"max_tokens":3,"max_completion_tokens":5,"tool_choice":`
	for choice, want := range map[string]any{
		`"none"`: nil, `{"type":"none"}`: nil, `{"type":"required"}`: "required",
		`{"type":"function","name":"lookup"}`:              "lookup",
		`{"type":"function","function":{"name":"lookup"}}`: "lookup",
		`{"type":"function"}`:                              "auto", `{"type":"unsupported"}`: nil,
	} {
		raw, err := ChatPayload(ChatCompletions, []byte(base+choice+"}"))
		if err != nil {
			t.Fatal(choice, err)
		}
		var out fields
		if err = json.Unmarshal(raw, &out); err != nil {
			t.Fatal(err)
		}
		if out["tool_choice"] != want || (out["tools"] == nil) != strings.Contains(choice, "none") ||
			out["parallel_tool_calls"] != false || out["stream_options"].(fields)["include_usage"] != false ||
			out["max_tokens"] != float64(3) || out["max_completion_tokens"] != nil {
			t.Fatalf("choice %s: %s", choice, raw)
		}
	}
}

func TestResponsesReasoningAndEffortProfiles(t *testing.T) {
	catalog := map[string]EffortProfile{"deepseek-v4.1-flash": {Supported: []string{"max", "low", "high"}, Default: "low"}}
	for input, want := range map[string]any{
		``: "low", `,"reasoning":{"effort":"xhigh"}`: "high", `,"reasoningEffort":"minimal"`: "low",
		`,"reasoning_effort":"future"`: "future", `,"reasoning":{"effort":"none"}`: nil,
		`,"thinking":{"type":"disabled"},"reasoning_effort":"high"`: nil,
	} {
		raw, err := ChatPayloadWithEfforts(Responses, []byte(`{"model":"deepseek-v4.1-flash","input":"test","parallel_tool_calls":false,"tool_choice":{"type":"function","name":"lookup"}`+input+"}"), catalog)
		if err != nil {
			t.Fatal(err)
		}
		var out fields
		if err = json.Unmarshal(raw, &out); err != nil {
			t.Fatal(err)
		}
		if out["reasoning_effort"] != want || out["reasoning"] != nil || out["reasoningEffort"] != nil ||
			(out["thinking"].(fields)["type"] == "disabled") != (want == nil) ||
			out["parallel_tool_calls"] != false || out["tool_choice"] != "lookup" || out["stream_options"].(fields)["include_usage"] != true {
			t.Fatalf("reasoning %s: %s", input, raw)
		}
	}
}
