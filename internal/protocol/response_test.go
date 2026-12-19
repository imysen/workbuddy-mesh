package protocol

import (
	"bytes"
	"errors"
	"io"
	"strings"
	"testing"
	"testing/iotest"
)

func TestSSEChatFrameBoundariesAndUsage(t *testing.T) {
	frames := []string{
		"\xef\xbb\xbf: ping\r\n\r\n",
		"data: {\"choices\":[\r\ndata: {\"delta\":{\"content\":\"你好\"}}]}\r\n\r\n",
		"data:{\"choices\":[],\"usage\":{\"prompt_tokens\":8,\"completion_tokens\":0}}\n\n",
		"data: {\"choices\":[],\"usage\":{\"completion_tokens\":5,\"credits\":\"0.750\"}}\n\n",
		"data: [DONE]\n\n",
	}
	source := iotest.OneByteReader(strings.NewReader(strings.Join(frames, "") + "data: trailing\n\n"))
	n := 0
	got, err := RelaySSE(ChatCompletions, source, func(frame []byte) error {
		if n >= len(frames) || string(frame) != frames[n] {
			t.Fatal("event boundaries or raw bytes changed")
		}
		n++
		return nil
	})
	if err != nil || n != len(frames) || got == nil || got.InputTokens == nil || *got.InputTokens != 8 || got.OutputTokens == nil || *got.OutputTokens != 5 || got.Credits == nil || *got.Credits != "0.750" {
		t.Fatalf("invalid chat relay: %d frames, %v", n, err)
	}
}

func TestSSEResponsesTermination(t *testing.T) {
	s := "event: response.output_text.delta\ndata: {\"type\":\"response.output_text.delta\",\"delta\":\"[DONE]\"}\n\n" +
		"event: response.completed\ndata: {\"type\":\"response.completed\",\"response\":{\"status\":\"completed\",\"usage\":{\"input_tokens\":7,\"output_tokens\":0}}}\n\n"
	var out bytes.Buffer
	usage, err := RelaySSE(Responses, strings.NewReader(s), func(b []byte) error { _, err := out.Write(b); return err })
	if err != nil || out.String() != s || usage == nil || *usage.InputTokens != 7 || *usage.OutputTokens != 0 || usage.Credits != nil {
		t.Fatalf("incorrect response stream: %v", err)
	}
	// No trailing read: an HTTP stream may stay open after its terminal event.
	r, w := io.Pipe()
	defer r.Close()
	defer w.Close()
	done := make(chan error, 1)
	go func() { _, err := RelaySSE(Responses, r, func([]byte) error { return nil }); done <- err }()
	if _, err := io.WriteString(w, s); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

func TestSSEInterruptAndErrors(t *testing.T) {
	chatUsage := "data: {\"usage\":{\"prompt_tokens\":5},\"choices\":[]}\n\n"
	for _, tt := range []struct {
		name, op, src string
		want          error
	}{
		{"partial", ChatCompletions, chatUsage + "data: [DONE]\n", ErrIncomplete},
		{"eof-after-finish-reason", ChatCompletions, "data: {\"choices\":[{\"finish_reason\":\"stop\"}]}\n\n", ErrIncomplete},
		{"json-error", ChatCompletions, chatUsage + "data: {\"error\":{\"message\":\"sensitive\"}}\n\ndata: [DONE]\n\n", ErrUpstream},
		{"event-error", Responses, "event: error\ndata: private\n\n", ErrUpstream},
		{"incomplete", Responses, "data: {\"type\":\"response.incomplete\"}\n\n", ErrUpstream},
		{"conflicting-status", Responses, "data: {\"type\":\"response.completed\",\"response\":{\"status\":\"failed\"}}\n\n", ErrUpstream},
		{"conflicting-event", Responses, "event: response.completed\ndata: {\"type\":\"response.output_text.delta\"}\n\n", ErrInvalidResponse},
		{"wrong-terminal", Responses, "data: [DONE]\n\n", ErrInvalidResponse},
		{"invalid-json", ChatCompletions, "data: {\n\n", ErrInvalidResponse},
		{"oversize", ChatCompletions, "data: " + strings.Repeat("x", MaxEventBytes) + "\n\n", ErrTooLarge},
	} {
		t.Run(tt.name, func(t *testing.T) {
			var out strings.Builder
			usage, err := RelaySSE(tt.op, strings.NewReader(tt.src), func(b []byte) error { _, err := out.Write(b); return err })
			if !errors.Is(err, tt.want) || strings.Contains(out.String(), "sensitive") || strings.Contains(out.String(), "private") || strings.Contains(out.String(), "[DONE]") {
				t.Fatalf("incorrect result: %v", err)
			}
			if strings.HasPrefix(tt.src, chatUsage) && (usage == nil || usage.InputTokens == nil || *usage.InputTokens != 5) {
				t.Fatal("lost known usage on interruption")
			}
		})
	}
	stop := errors.New("downstream disconnected")
	calls := 0
	_, err := RelaySSE(ChatCompletions, strings.NewReader(chatUsage+"data: [DONE]\n\n"), func(b []byte) error { calls++; return stop })
	if err != stop || calls != 1 {
		t.Fatal("emitted more events after cancellation")
	}
}

func TestNonStreamingCompletion(t *testing.T) {
	for _, tt := range []struct {
		op, raw string
		want    error
	}{
		{ChatCompletions, `{"choices":[{"finish_reason":"stop"}],"usage":{"prompt_tokens":20}}`, nil},
		{Responses, `{"status":"completed","usage":{"output_tokens":0}}`, nil},
		{Responses, `{"status":"failed","error":{"message":"sensitive"}}`, ErrUpstream},
		{Responses, `{"status":"in_progress"}`, ErrIncomplete},
		{ChatCompletions, `{"choices":[{"finish_reason":null}]}`, ErrIncomplete},
		{ChatCompletions, `{"choices":[{"finish_reason":"stop"}],"usage":{"prompt_tokens":-1}}`, ErrInvalidResponse},
	} {
		got, err := ParseResponse(tt.op, []byte(tt.raw))
		if !errors.Is(err, tt.want) || tt.want == nil && (got == nil || got.Credits != nil) {
			t.Fatalf("unexpected response result: %v", err)
		}
	}
}
