package protocol

import (
	"encoding/json"
	"math"
	"slices"
	"strings"
	"unicode/utf8"
)

func ValidModel(name string) bool {
	return strings.TrimSpace(name) != "" && strings.TrimSpace(name) == name && utf8.ValidString(name) && utf8.RuneCountInString(name) <= 160 && !strings.ContainsAny(name, "\r\n\x00")
}

func ValidModels(models []string) bool {
	if models == nil {
		return false
	}
	seen := make(map[string]bool, len(models))
	for _, model := range models {
		if !ValidModel(model) || seen[model] {
			return false
		}
		seen[model] = true
	}
	return true
}

type object map[string]json.RawMessage

func text(data json.RawMessage) string {
	var s string
	if json.Unmarshal(data, &s) != nil {
		return ""
	}
	return s
}

func objects(data json.RawMessage, allowEmpty bool) ([]object, bool) {
	var list []object
	if json.Unmarshal(data, &list) != nil || list == nil || !allowEmpty && len(list) == 0 {
		return nil, false
	}
	for _, item := range list {
		if len(item) == 0 {
			return nil, false
		}
	}
	return list, true
}

// ValidateRequest 是中控分配名额前和 Worker 发出请求前共同使用的入口。
// 只读原始载荷；调用方发送原 JSON，不用此返回值重新序列化请求。
func ValidateRequest(operation string, payload []byte) (Request, error) {
	return validateRequest(operation, payload, nil)
}

func validateRequest(operation string, payload []byte, bridge *responseTools) (Request, error) {
	if len(payload) > MaxRequestBytes {
		return Request{}, ErrTooLarge
	}
	if operation != ChatCompletions && operation != Responses || !strictJSON(payload, nil) {
		return Request{}, ErrInvalidRequest
	}
	var body object
	if json.Unmarshal(payload, &body) != nil {
		return Request{}, ErrInvalidRequest
	}
	req := Request{Model: text(body["model"])}
	if !ValidModel(req.Model) {
		return Request{}, ErrInvalidRequest
	}
	for k, v := range body {
		if string(v) == "null" && k != "tool_choice" {
			if operation == Responses && member(k, "include", "client_metadata", "prompt_cache_key", "reasoning") {
				continue
			}
			return Request{}, ErrInvalidRequest
		}
		switch k {
		case "model":
		case "include", "client_metadata":
			// Responses client preferences, never forwarded to domestic Chat.
			if operation != Responses {
				return Request{}, ErrInvalidRequest
			}
		case "prompt_cache_key":
			if v[0] != '"' {
				return Request{}, ErrInvalidRequest
			}
		case "stream":
			if json.Unmarshal(v, &req.Stream) != nil {
				return Request{}, ErrInvalidRequest
			}
		case "parallel_tool_calls":
			if string(v) != "true" && string(v) != "false" {
				return Request{}, ErrInvalidRequest
			}
		case "stream_options":
			var options object
			if json.Unmarshal(v, &options) != nil {
				return Request{}, ErrInvalidRequest
			}
			for name, flag := range options {
				if !member(name, "include_usage", "include_obfuscation") || !member(string(flag), "true", "false") {
					return Request{}, ErrInvalidRequest
				}
			}
		case "tool_choice":
			// Chat and Responses clients use both nested and flat function choices.
			// The adapter extracts only the choice string, never the whole object.
		case "reasoning_effort", "reasoningEffort":
			if v[0] != '"' {
				return Request{}, ErrInvalidRequest
			}
		case "reasoning":
			var reasoning object
			if operation != Responses || json.Unmarshal(v, &reasoning) != nil {
				return Request{}, ErrInvalidRequest
			}
			if effort := reasoning["effort"]; len(effort) != 0 && effort[0] != '"' && string(effort) != "null" {
				return Request{}, ErrInvalidRequest
			}
		case "thinking":
			var thinking object
			if json.Unmarshal(v, &thinking) != nil || len(thinking) != 1 || !member(text(thinking["type"]), "enabled", "disabled") {
				return Request{}, ErrInvalidRequest
			}
		case "temperature":
			var temp float64
			if json.Unmarshal(v, &temp) != nil || math.IsNaN(temp) || temp < 0 || temp > 2 {
				return Request{}, ErrInvalidRequest
			}
		case "max_tokens", "max_completion_tokens", "max_output_tokens":
			var limit int32
			if (operation == Responses) != (k == "max_output_tokens") || json.Unmarshal(v, &limit) != nil || limit < 1 {
				return Request{}, ErrInvalidRequest
			}
		case "top_p":
			var top float64
			if json.Unmarshal(v, &top) != nil || top < 0 || top > 1 {
				return Request{}, ErrInvalidRequest
			}
		case "stop":
			var stops []string
			if operation != ChatCompletions {
				return Request{}, ErrInvalidRequest
			}
			if text(v) != "" {
				stops = []string{text(v)}
			} else if json.Unmarshal(v, &stops) != nil || len(stops) == 0 || len(stops) > 4 {
				return Request{}, ErrInvalidRequest
			}
			for _, stop := range stops {
				if stop == "" || len(stop) > 4096 {
					return Request{}, ErrInvalidRequest
				}
			}
		case "response_format":
			var format object
			if operation != ChatCompletions || json.Unmarshal(v, &format) != nil || len(format) != 1 || !member(text(format["type"]), "text", "json_object") {
				return Request{}, ErrInvalidRequest
			}
		case "tools":
			if (operation == Responses && !bridge.walk(v, "")) || (operation == ChatCompletions && !validChatTools(v)) {
				return Request{}, ErrInvalidRequest
			}
		case "messages":
			if operation != ChatCompletions {
				return Request{}, ErrInvalidRequest
			}
		case "input":
			if operation != Responses {
				return Request{}, ErrInvalidRequest
			}
		case "store", "background":
			if operation != Responses || string(v) != "false" {
				return Request{}, ErrInvalidRequest
			}
		default:
			return Request{}, ErrInvalidRequest
		}
	}
	if operation == ChatCompletions {
		messages, ok := objects(body["messages"], false)
		if !ok {
			return Request{}, ErrInvalidRequest
		}
		for _, msg := range messages {
			if !slices.Contains([]string{"user", "system", "developer", "assistant", "tool"}, text(msg["role"])) || !validMessage(msg, operation) {
				return Request{}, ErrInvalidRequest
			}
		}
	} else if text(body["input"]) == "" {
		items, ok := objects(body["input"], false)
		if !ok {
			return Request{}, ErrInvalidRequest
		}
		hasMessage := false
		for _, item := range items {
			if !validResponseInput(item) {
				return Request{}, ErrInvalidRequest
			}
			if !member(text(item["type"]), "reasoning", "item_reference") {
				hasMessage = true
			}
		}
		if !hasMessage {
			return Request{}, ErrInvalidRequest
		}
	}
	return req, nil
}

func validChatTools(data json.RawMessage) bool {
	tools, ok := objects(data, true)
	if !ok {
		return false
	}
	for _, tool := range tools {
		if text(tool["type"]) != "function" {
			return false
		}
		var fn object
		if len(tool) != 2 || json.Unmarshal(tool["function"], &fn) != nil {
			return false
		}
		if strings.TrimSpace(text(fn["name"])) == "" {
			return false
		}
		for key, val := range fn {
			switch key {
			case "name":
			case "description":
				if val[0] != '"' {
					return false
				}
			case "parameters":
				if val[0] != '{' {
					return false
				}
			case "strict":
				if string(val) != "true" && string(val) != "false" {
					return false
				}
			default:
				return false
			}
		}
	}
	return true
}

func validMessage(msg object, op string) bool {
	role := text(msg["role"])
	for k, v := range msg {
		switch k {
		case "role":
		case "id", "status", "phase":
			if op != Responses {
				return false
			}
		case "type":
			if op != Responses || text(v) != "message" {
				return false
			}
		case "name":
			if op != ChatCompletions || text(v) == "" {
				return false
			}
		case "reasoning_content", "reasoning":
			if role != "assistant" || op != ChatCompletions || (v[0] != '"' && string(v) != "null") {
				return false
			}
		case "content":
			if v[0] == '"' || string(v) == "null" && role == "assistant" && msg["tool_calls"] != nil {
				continue
			}
			parts, ok := objects(v, false)
			if !ok {
				return false
			}
			for _, part := range parts {
				kind := text(part["type"])
				payload := part["text"]
				if op == ChatCompletions && len(part) != 2 || len(payload) == 0 || payload[0] != '"' {
					return false
				}
				if op == ChatCompletions && kind != "text" || op == Responses && !member(kind, "input_text", "text", "output_text", "summary_text") {
					return false
				}
			}
		case "tool_call_id":
			if op != ChatCompletions || role != "tool" || text(v) == "" {
				return false
			}
		case "tool_calls":
			if op != ChatCompletions || role != "assistant" {
				return false
			}
			calls, ok := objects(v, false)
			if !ok {
				return false
			}
			for _, call := range calls {
				var fn object
				if len(call) != 3 || text(call["id"]) == "" || text(call["type"]) != "function" || json.Unmarshal(call["function"], &fn) != nil || len(fn) != 2 || text(fn["name"]) == "" || text(fn["arguments"]) == "" {
					return false
				}
			}
		default:
			return false
		}
	}
	return (msg["content"] != nil || msg["tool_calls"] != nil) && (role != "tool" || msg["tool_call_id"] != nil)
}

func validResponseInput(item object) bool {
	switch text(item["type"]) {
	case "", "message":
		return slices.Contains([]string{"system", "developer", "user", "assistant"}, text(item["role"])) && validMessage(item, Responses)
	case "function_call":
		return text(item["call_id"]) != "" && text(item["name"]) != "" && text(item["arguments"]) != ""
	case "function_call_output":
		return text(item["call_id"]) != "" && len(item["output"]) != 0
	case "reasoning", "item_reference":
		return true
	default:
		return false
	}
}
