package protocol

import (
	"encoding/json"
	"strings"
)

func normalizeTextParts(msg fields) {
	parts, _ := msg["content"].([]any)
	for i, raw := range parts {
		part, _ := raw.(fields)
		kind, _ := part["type"].(string)
		kind = strings.TrimSpace(kind)
		switch kind {
		case "input_text", "text", "output_text", "summary_text", "refusal":
			content, _ := part["text"].(string)
			if kind == "refusal" && content == "" {
				content, _ = part["refusal"].(string)
			}
			parts[i] = fields{"type": "text", "text": content}
		}
	}
}

// Only the projection below goes to the provider; metadata and future rendering
// options must not break requests or override the Worker's transport settings.
func wireOption(op, k string) bool {
	switch k {
	case "model", "stream", "stream_options", "temperature", "top_p",
		"tools", "tool_choice", "parallel_tool_calls", "prompt_cache_key",
		"conversation_id", "conversationId", "reasoning", "reasoning_effort", "reasoningEffort", "thinking",
		"max_tokens", "max_completion_tokens":
		return true
	case "input", "text", "max_output_tokens":
		return op == Responses
	case "messages", "response_format", "stop", "seed", "top_k", "min_p", "frequency_penalty",
		"presence_penalty", "repetition_penalty", "logit_bias", "logprobs", "top_logprobs",
		"enable_thinking", "thinking_budget", "verbosity":
		return op == ChatCompletions
	}
	return false
}

// Manager gateway.clamp_max_tokens avoids an upstream int32 overflow being
// reported as a retryable 503. As in 2API, an explicit max_tokens wins over
// max_completion_tokens; a non-positive alias means "not set".
func normalizeTokenBudget(req fields) {
	const managerCeiling = 1_000_000
	for _, key := range []string{"max_output_tokens", "max_tokens", "max_completion_tokens"} {
		n, ok := req[key].(json.Number)
		if !ok {
			continue
		}
		v, _ := n.Float64()
		if v > managerCeiling {
			v = managerCeiling
		}
		if v == float64(int64(v)) && (key != "max_completion_tokens" || v > 0) {
			req["max_tokens"] = int64(v)
		} else if key == "max_output_tokens" {
			req["max_tokens"] = n
		}
		break
	}
	delete(req, "max_completion_tokens")
	delete(req, "max_output_tokens")
	// 2API clampGPTMinMaxTokens: GPT probes below 16 get upstream 11133.
	if v, ok := req["max_tokens"].(int64); ok && v < 16 && strings.Contains(strings.ToLower(req["model"].(string)), "gpt-") {
		req["max_tokens"] = int64(16)
	}
}

func validOutputFormat(raw json.RawMessage, flat bool) bool {
	if len(raw) == 0 || string(raw) == "null" {
		return flat
	}
	var f object
	if json.Unmarshal(raw, &f) != nil {
		return false
	}
	for key := range f {
		if member(strings.ToLower(key), "upstream", "endpoint", "headers", "authorization", "api_key", "nodeid", "accountref") {
			return false
		}
	}
	switch text(f["type"]) {
	case "text", "json_object":
		return true
	case "json_schema":
		if !flat {
			var schema object
			if json.Unmarshal(f["json_schema"], &schema) != nil {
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
