package protocol

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
)

func TestResponsesToolImagesAndSchema(t *testing.T) {
	body := `{"model":"glm-5.4","client_extension":{"x":true},"input":[
 {"role":"user","content":"read"},
 {"type":"function_call","call_id":"a","name":"read","arguments":"{}"},
 {"type":"function_call","call_id":"b","name":"read","arguments":"{}"},
 {"type":"function_call_output","call_id":"a","output":[{"type":"input_text","text":"file"},{"type":"input_image","image_url":"data:image/png;base64,YQ==","detail":"high"}]},
 {"type":"function_call_output","call_id":"b","output":[{"type":"image_url","image_url":{"url":"data:image/png;base64,Yg=="}}]},
 {"role":"user","content":"next"}],"text":{"verbosity":"low","format":{"type":"json_schema","name":"answer","schema":{"type":"object"}}}}`
	b, err := ChatPayload(Responses, []byte(body))
	if err != nil {
		t.Fatal(err)
	}
	var obj fields
	if json.Unmarshal(b, &obj) != nil || obj["client_extension"] != nil || obj["response_format"].(fields)["json_schema"].(fields)["name"] != "answer" {
		t.Fatal("invalid projection")
	}
	m := obj["messages"].([]any)
	if len(m) != 6 || m[2].(fields)["content"] != "file" || m[3].(fields)["content"] != "[图片]" || m[4].(fields)["role"] != "user" || m[5].(fields)["content"] != "next" {
		t.Fatal("group order", string(b))
	}
	images := m[4].(fields)["content"].([]any)
	if len(images) != 2 || images[0].(fields)["image_url"].(fields)["detail"] != "high" || !strings.HasSuffix(images[1].(fields)["image_url"].(fields)["url"].(string), "Yg==") {
		t.Fatal("lost detail/order")
	}
}

func TestAllowedAndDeferredTools(t *testing.T) {
	const defs = `{"model":"m","input":"x","tools":[{"type":"function","name":"one"},{"type":"function","name":"two"}],"tool_choice":{"type":"allowed_tools","mode":"required","tools":[{"type":"function","name":"one"}]}}`
	b, err := ChatPayload(Responses, []byte(defs))
	if err != nil || strings.Contains(string(b), "two") || !strings.Contains(string(b), `"tool_choice":"required"`) || !strings.Contains(string(b), `"name":"one"`) {
		t.Fatal(string(b), err)
	}
	if _, err = ChatPayload(Responses, []byte(strings.Replace(defs, `"one"}]}`, `"missing"}]}`, 1))); err == nil {
		t.Fatal("required unknown choice was widened")
	}
	const search = `{"model":"m","input":[{"role":"user","content":"hello"},{"type":"additional_tools","tools":[{"type":"function","name":"loaded","defer_loading":true}]}],"tools":[{"type":"function","name":"hidden","defer_loading":true},{"type":"tool_search","execution":"client"}]}`
	b, err = ChatPayload(Responses, []byte(search))
	if err != nil || strings.Contains(string(b), "hidden") || !strings.Contains(string(b), "loaded") || !strings.Contains(string(b), "tool_search") {
		t.Fatal(string(b), err)
	}
}

func TestResponsesTerminalParity(t *testing.T) {
	for _, tc := range []struct {
		delta, finish, status, reason string
		want                          error
	}{
		{`{"content":"partial"}`, "length", "incomplete", "max_output_tokens", nil},
		{`{"content":"partial"}`, "content_filter", "incomplete", "content_filter", nil},
		{`{"reasoning_content":"thought"}`, "stop", "failed", "empty_reasoning_only", ErrEmptyReasoning},
		{`{"reasoning_content":"thought","content":"text"}`, "stop", "completed", "summary_text", nil},
	} {
		event := `data: {"choices":[{"delta":` + tc.delta + `,"finish_reason":"` + tc.finish + `"}],"usage":{"prompt_tokens":10,"completion_tokens":1,"credit":0.01}}` + "\n\ndata: [DONE]\n\n"
		for _, stream := range []bool{false, true} {
			got, err := converted(Responses, event, stream)
			if err != nil || !strings.Contains(got, `"status":"`+tc.status+`"`) || !strings.Contains(got, tc.reason) {
				t.Fatal(tc, stream, got, err)
			}
			var u *Usage
			if stream {
				var emitted strings.Builder
				u, err = RelaySSE(Responses, strings.NewReader(got), func(b []byte) error { emitted.Write(b); return nil })
				if !strings.Contains(emitted.String(), "response."+tc.status) {
					t.Fatal("lost terminal", err)
				}
			} else {
				u, err = ParseResponse(Responses, []byte(got))
			}
			if !errors.Is(err, tc.want) || u == nil || u.Credits == nil || *u.Credits != "0.01" {
				t.Fatal(tc, stream, err, u)
			}
			if _, err = converted(Responses, strings.Split(event, "data: [DONE]")[0], stream); err == nil {
				t.Fatal("network interrupt misclassified")
			}
		}
	}
}

func TestClientToolRoundTrip(t *testing.T) {
	for _, tc := range []struct{ decl, name, args, output string }{
		{`{"type":"custom","name":"patch"}`, "patch", `{"input":"test"}`, `"type":"custom_tool_call"`},
		{`{"type":"tool_search","execution":"client"}`, "tool_search", `{"query":"test"}`, `"type":"tool_search_call"`},
	} {
		for _, stream := range []bool{false, true} {
			req := `{"model":"m","input":"x","tools":[` + tc.decl + `],"stream":` + jsonString(stream) + "}"
			b, err := ChatPayload(Responses, []byte(req))
			if err != nil || !strings.Contains(string(b), tc.name) {
				t.Fatal(string(b), err)
			}
			event := `data: {"choices":[{"delta":{"tool_calls":[{"id":"call","index":0,"function":{"name":"` + tc.name + `","arguments":` + jsonString(tc.args) + `}}]},"finish_reason":"tool_calls"}]}` + "\n\ndata: [DONE]\n\n"
			upstream := &http.Response{Header: http.Header{"Content-Type": {"text/event-stream"}}, Body: io.NopCloser(strings.NewReader(event))}
			reply, err := ConvertChat(t.Context(), upstream, ExecutionRequest{Operation: Responses, Payload: []byte(req)})
			if err != nil {
				t.Fatal(err)
			}
			got, err := io.ReadAll(reply.Body)
			reply.Body.Close()
			if err != nil || !strings.Contains(string(got), tc.output) || !strings.Contains(string(got), tc.args[1:len(tc.args)-1]) {
				t.Fatal(string(got), err)
			}
		}
	}
}

func TestUsageAliasPriority(t *testing.T) {
	for _, key := range []string{"prompt_cache_hit_tokens", "cache_read_input_tokens", "cached_tokens"} {
		u, err := usageOf(ChatCompletions, []byte(`{"prompt_tokens":100,"prompt_tokens_details":{"cached_tokens":0},"`+key+`":40,"credit":"0.123456789012345678","credits":1}`))
		if err != nil || u == nil || u.CachedTokens == nil || *u.CachedTokens != 40 || u.Credits == nil || *u.Credits != "0.123456789012345678" {
			t.Fatal(key, u, err)
		}
	}
}

func TestRepairToolHistoryAndEmptyText(t *testing.T) {
	raw := `{"model":"m","messages":[{"role":"user","content":[{"type":"text","text":""},{"type":"text","text":"keep"}]},{"role":"tool","tool_call_id":"lost","content":"orphan"},{"role":"tool","tool_call_id":"early","content":"result"},{"role":"assistant","tool_calls":[{"type":"function","function":{"name":"lookup","arguments":"{}"},"id":"early"}]}],"tools":[{"type":"function","function":{"name":"lookup","parameters":{"type":"object","properties":{"type":{"enum":["a","b"]}}}}}]}`
	sent, err := ChatPayload(ChatCompletions, []byte(raw))
	s := string(sent)
	if err != nil || strings.Contains(s, "orphan") || strings.Contains(s, `"text":""`) || !strings.Contains(s, "keep") || !strings.Contains(s, `"type":"string"`) || strings.Index(s, `"role":"assistant"`) > strings.Index(s, "result") || !strings.Contains(s, "result") {
		t.Fatal(s, err)
	}
}

func TestDebitPrecisionAndSplitUsage(t *testing.T) {
	for src, want := range map[string]string{"1.23e-7": "0.000000123", "0e-9": "0", "1e-18": "0.000000000000000001", "1e-19": "", "-1": "", "1e999999": ""} {
		u, err := usageOf(ChatCompletions, []byte(`{"credit":`+src+`,"prompt_tokens":100,"prompt_cache_hit_tokens":55}`))
		if err != nil || u == nil || (want == "") != (u.Credits == nil) || want != "" && *u.Credits != want {
			t.Fatal(src, u, err)
		}
		tail, _ := usageOf(ChatCompletions, []byte(`{"prompt_tokens_details":{"cached_tokens":0}}`))
		if *mergeUsage(u, tail).CachedTokens != 55 {
			t.Fatal("lost earlier positive cache count")
		}
	}
}

func TestMixedToolImageFormats(t *testing.T) {
	for _, tc := range []struct{ op, body string }{
		{ChatCompletions, `{"model":"m","messages":[
    {"role":"user","content":[{"type":"input_image","image_url":"https://example.invalid/a","detail":"high"}]},
    {"role":"assistant","tool_calls":[{"id":"a","type":"function","function":{"name":"read","arguments":"{}"}}]},
    {"role":"tool","tool_call_id":"a","content":[{"type":"image","source":{"type":"base64","media_type":"image/jpeg","data":"YWJj"}},{"type":"image","source":{"type":"url","url":"https://example.invalid/b"}}]}]}`},
		{Responses, `{"model":"m","input":[
    {"role":"user","content":[{"type":"image_url","image_url":{"url":"https://example.invalid/a","detail":"high"}}]},
    {"type":"function_call","call_id":"a","name":"read","arguments":"{}"},
    {"type":"function_call_output","call_id":"a","output":[{"type":"image","source":{"type":"base64","media_type":"image/jpeg","data":"YWJj"}},{"type":"unknown","value":1},{"type":"input_image","url":"https://example.invalid/b"}]}]}`},
	} {
		raw, err := ChatPayload(tc.op, []byte(tc.body))
		var req fields
		if err != nil || json.Unmarshal(raw, &req) != nil {
			t.Fatal(tc.op, err)
		}
		msgs := req["messages"].([]any)
		if len(msgs) != 4 || msgs[2].(fields)["role"] != "tool" || msgs[3].(fields)["role"] != "user" || len(msgs[3].(fields)["content"].([]any)) != 2 {
			t.Fatal(string(raw))
		}
		for _, s := range []string{`"detail":"high"`, "https://example.invalid/a", "https://example.invalid/b", "data:image/jpeg;base64,YWJj"} {
			if strings.Count(string(raw), s) != 1 || strings.Contains(jsonString(msgs[2]), "YWJj") {
				t.Fatal(string(raw))
			}
		}
	}
}

func TestAllowedToolsIdentity(t *testing.T) {
	for _, tc := range []struct{ op, body, want string }{
		{ChatCompletions, `{"model":"m","messages":[{"role":"user","content":"go"}],"tools":[{"type":"function","function":{"name":"one"}},{"type":"function","function":{"name":"two"}}],"tool_choice":{"type":"allowed_tools","allowed_tools":{"mode":"auto","tools":[{"type":"function","function":{"name":"one"}}]}}}`, "one"},
		{Responses, `{"model":"m","input":"go","tools":[{"type":"function","name":"read"},{"type":"namespace","name":"docs","tools":[{"type":"function","name":"read"}]}],"tool_choice":{"type":"allowed_tools","mode":"auto","tools":[{"type":"function","namespace":"docs","name":"read"}]}}`, "docs__read"},
	} {
		raw, err := ChatPayload(tc.op, []byte(tc.body))
		var req fields
		if err != nil || json.Unmarshal(raw, &req) != nil {
			t.Fatal(tc.op, err)
		}
		tools, _ := req["tools"].([]any)
		if len(tools) != 1 || tools[0].(fields)["function"].(fields)["name"] != tc.want || req["tool_choice"] != "auto" {
			t.Fatal(string(raw))
		}
	}
}

func TestEmptyCallListWithText(t *testing.T) {
	const req = `{"model":"m","messages":[{"role":"assistant","content":"history","tool_calls":[]},{"role":"user","content":"go"}]}`
	b, err := ChatPayload(ChatCompletions, []byte(req))
	if err != nil || strings.Contains(string(b), "tool_calls") || !strings.Contains(string(b), "history") {
		t.Fatal(string(b), err)
	}
	if _, err = ChatPayload(ChatCompletions, []byte(strings.Replace(req, `"history"`, "null", 1))); err == nil {
		t.Fatal("empty assistant without calls")
	}
}
