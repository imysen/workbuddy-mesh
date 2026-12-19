package protocol

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
)

func converted(op, events string, stream bool) (string, error) {
	q := fields{"model": "m", "stream": stream}
	if op == Responses {
		q["input"] = "hello"
	} else {
		q["messages"] = []fields{{"role": "user", "content": "hello"}}
	}
	payload, _ := json.Marshal(q)
	upstream := &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"text/event-stream"}}, Body: io.NopCloser(strings.NewReader(events))}
	res, err := ConvertChat(context.Background(), upstream, ExecutionRequest{ExecutionID: "test", Operation: op, Payload: payload})
	if err != nil {
		return "", err
	}
	defer res.Body.Close()
	b, err := io.ReadAll(res.Body)
	return string(b), err
}
func TestNoFalseCompletion(t *testing.T) {
	const partial = "data: {\"choices\":[{\"delta\":{\"content\":\"partial\"}}]}\n\n"
	const done = "data: [DONE]\n\n"
	for _, op := range []string{Responses, ChatCompletions} {
		for _, stream := range []bool{false, true} {
			for _, src := range []string{done, partial, partial + done, ": ping\n\n" + done} {
				got, err := converted(op, src, stream)
				if err == nil || strings.Contains(got, "[DONE]") || strings.Contains(got, "response.completed") {
					t.Fatalf("incomplete stream reported success: %s %v", op, stream)
				}
			}
		}
	}
}
func TestMessageFallbackToolAndUsage(t *testing.T) {
	const body = `data: {"choices":[{"message":{"role":"assistant","content":"welcome"},"finish_reason":"stop"}],"usage":{"prompt_tokens":3,"completion_tokens":1,"credits":0.123456789012345678}}

data: [DONE]

`
	const tools = `data: {"choices":[{"delta":{"tool_calls":[{"index":0,"type":"function","id":"c1","function":{"name":"lookup","arguments":"{\"key\":"}}]}}]}

data: {"choices":[{"delta":{"tool_calls":[{"index":0,"function":{"arguments":"1}"}}]},"finish_reason":"tool_calls"}]}

data: [DONE]

`
	for _, op := range []string{Responses, ChatCompletions} {
		for _, stream := range []bool{false, true} {
			for _, input := range []string{body, tools} {
				got, err := converted(op, input, stream)
				if err != nil {
					t.Fatal(op, stream, err)
				}
				if input == body && (!strings.Contains(got, "welcome") || !strings.Contains(got, "0.123456789012345678")) {
					t.Fatalf("lost usage or message: %s", got)
				}
				if input == tools && (!strings.Contains(got, "lookup") || !strings.Contains(got, "c1")) {
					t.Fatal("lost tool")
				}
				if stream {
					_, err = RelaySSE(op, strings.NewReader(got), func([]byte) error { return nil })
				} else {
					_, err = ParseResponse(op, []byte(got))
				}
				if err != nil {
					t.Fatal(err)
				}
			}
		}
	}
}
func TestResponsesToolRequest(t *testing.T) {
	raw := []byte(`{"model":"m","input":[{"type":"function_call","name":"lookup","call_id":"c","arguments":"{}"},{"type":"function_call_output","call_id":"c","output":"result"}],"tools":[{"name":"lookup","type":"function"}],"store":false}`)
	got, err := ChatPayload(Responses, raw)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(got), `"tool_call_id":"c"`) || !strings.Contains(string(got), `"stream":true`) || strings.Contains(string(got), `"store"`) {
		t.Fatalf("bad conversion: %s", got)
	}
	if _, err = ValidateRequest(ChatCompletions, got); err != nil {
		t.Fatal(err)
	}
}
