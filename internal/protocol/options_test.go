package protocol

import (
	"strings"
	"testing"
)

func TestClientGenerationOptions(t *testing.T) {
	body := `{"model":"m","messages":[{"role":"user","content":"x"}],`
	opts := `"max_tokens":64,"top_p":0.4,"stop":["DONE"],"response_format":{"type":"json_object"}`
	got, err := ChatPayload(ChatCompletions, []byte(body+opts+"}"))
	if err != nil || !strings.Contains(string(got), `"max_tokens":64`) || !strings.Contains(string(got), `"stop":["DONE"]`) {
		t.Fatal(string(got), err)
	}
	for _, invalid := range []string{`"max_tokens":0`, `"max_tokens":3,"max_completion_tokens":5`, `"top_p":2`, `"stop":[""]`, `"response_format":{"type":"text","upstream":"x"}`} {
		if _, err := ChatPayload(ChatCompletions, []byte(body+invalid+"}")); err == nil {
			t.Fatal(invalid)
		}
	}
	got, err = ChatPayload(Responses, []byte(`{"model":"m","input":"x","max_output_tokens":100}`))
	if err != nil || !strings.Contains(string(got), `"max_tokens":100`) || strings.Contains(string(got), "max_output_tokens") {
		t.Fatal(string(got), err)
	}
}
