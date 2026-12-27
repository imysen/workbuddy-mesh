package protocol

import "encoding/json"

// Only the projection below goes to the provider; metadata and future rendering
// options must not break requests or override the Worker's transport settings.
func wireOption(k string) bool {
	switch k {
	case "model", "stream", "stream_options", "messages", "input", "temperature", "top_p", "stop",
		"tools", "tool_choice", "parallel_tool_calls", "include", "client_metadata", "prompt_cache_key",
		"conversation_id", "conversationId", "reasoning", "reasoning_effort", "reasoningEffort", "thinking",
		"max_tokens", "max_completion_tokens", "max_output_tokens", "response_format", "text", "store", "background":
		return true
	}
	return false
}

func validOutputFormat(raw json.RawMessage, flat bool) bool {
	if len(raw) == 0 {
		return flat
	}
	var f object
	if json.Unmarshal(raw, &f) != nil {
		return false
	}
	switch text(f["type"]) {
	case "text", "json_object":
		return len(f) == 1
	case "json_schema":
		if !flat {
			var schema object
			if len(f) != 2 || json.Unmarshal(f["json_schema"], &schema) != nil {
				return false
			}
			f = schema
		}
		return text(f["name"]) != "" && len(f["schema"]) > 0 && f["schema"][0] == '{'
	}
	return false
}

func validImage(part object) bool {
	var block = fields{}
	for _, key := range []string{"type", "image_url", "url", "source"} {
		if raw := part[key]; raw != nil {
			var v any
			if json.Unmarshal(raw, &v) != nil {
				return false
			}
			block[key] = v
		}
	}
	return imageBlock(block) != nil
}
