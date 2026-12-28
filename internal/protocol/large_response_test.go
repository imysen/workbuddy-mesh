package protocol

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"testing"
)

func TestLargeEventsReachTerminalWithUsage(t *testing.T) {
	text := strings.Repeat("x", 1<<20) + "end-of-text"
	frame := `data: {"choices":[{"delta":{"content":"` + text + `"},"finish_reason":"stop"}],"usage":{"completion_tokens":7}}` + "\r\n\r\ndata: [DONE]\r\n\r\n"
	for _, op := range []string{ChatCompletions, Responses} {
		first, err := FirstChatFrame(strings.NewReader(frame))
		if err != nil {
			t.Fatal(err)
		}
		raw, err := io.ReadAll(first)
		if err != nil || string(raw) != frame {
			t.Fatal("first-frame check changed payload", err)
		}
		stream, err := converted(op, string(raw), true)
		if err != nil {
			t.Fatal(op, err)
		}
		var end, content bool
		u, err := RelaySSE(op, strings.NewReader(stream), func(b []byte) error {
			content = content || bytes.Contains(b, []byte(text))
			if op == Responses {
				end = bytes.HasPrefix(b, []byte("event: response.completed\n")) && bytes.Contains(b, []byte(text))
			} else {
				end = bytes.Equal(b, []byte("data: [DONE]\n\n"))
			}
			return nil
		})
		if err != nil || !end || !content || u == nil || u.OutputTokens == nil || *u.OutputTokens != 7 {
			t.Fatalf("%s: lost content, completion, or usage: %v", op, err)
		}
	}
}

func TestAggregatePastFormerResponseLimit(t *testing.T) {
	// Each frame is small; only their combined text exceeds 16 MiB.
	const size = 16 << 20
	delta := `data: {"choices":[{"delta":{"content":"` + strings.Repeat("x", 1<<18) + `"}}]}` + "\n\n"
	body := strings.Repeat(delta, 64) + `data: {"choices":[{"delta":{"content":"tail"},"finish_reason":"stop"}],"usage":{"completion_tokens":9}}` + "\n\ndata: [DONE]\n\n"
	raw, err := converted(ChatCompletions, body, false)
	if err != nil {
		t.Fatal(err)
	}
	u, err := ParseResponse(ChatCompletions, []byte(raw))
	if err != nil || u == nil || u.OutputTokens == nil || *u.OutputTokens != 9 {
		t.Fatal("lost full JSON response or usage", err)
	}
	var out struct {
		Choices []struct{ Message struct{ Content string } }
	}
	if err := json.Unmarshal([]byte(raw), &out); err != nil || len(out.Choices) != 1 {
		t.Fatal("invalid reply", err)
	}
	if text := out.Choices[0].Message.Content; len(text) != size+4 || !strings.HasSuffix(text, "tail") {
		t.Fatal("truncated reply")
	}
}

func TestParallelCallsWithSparseAndMissingIndexes(t *testing.T) {
	var events strings.Builder
	for i := 128; i >= 0; i-- {
		fmt.Fprintf(&events, `data: {"choices":[{"delta":{"tool_calls":[{"index":%d,"id":"c%d","function":{"name":"tool","arguments":"{"}}]}}]}`+"\n\n", i*2, i)
	}
	for i := 0; i < 129; i++ {
		fmt.Fprintf(&events, `data: {"choices":[{"delta":{"tool_calls":[{"id":"c%d","function":{"name":"tool","arguments":"}"}}]}}]}`+"\n\n", i)
	}
	events.WriteString(`data: {"choices":[{"delta":{"tool_calls":[{"id":"noargs","function":{"name":"empty","arguments":""}}]},"finish_reason":"tool_calls"}]}` + "\n\ndata: [DONE]\n\n")
	raw, err := converted(Responses, events.String(), false)
	if err != nil {
		t.Fatal(err)
	}
	var out struct {
		Output []struct {
			ID              string `json:"call_id"`
			Name, Arguments string
		}
	}
	if err := json.Unmarshal([]byte(raw), &out); err != nil || len(out.Output) != 130 {
		t.Fatal("lost parallel calls", err)
	}
	for i, call := range out.Output {
		if i == 1 {
			if call.ID != "noargs" || call.Arguments != "" {
				t.Fatal("unindexed call overwrote an existing call")
			}
			continue
		}
		if call.ID != fmt.Sprintf("c%d", max(0, i-1)) || call.Name != "tool" || call.Arguments != "{}" {
			t.Fatalf("mixed parallel calls at %d", i)
		}
	}
}
