package protocol

import (
	"bytes"
	"encoding/json"
	"strings"
	"unicode/utf8"
)

func ValidModel(name string) bool {
	return name != "" && strings.TrimSpace(name) == name && utf8.ValidString(name) && !strings.ContainsAny(name, "\r\n\x00")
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
		// Ignore client-only preferences, never pass arbitrary fields to Chat.
		if !wireOption(operation, k) {
			switch strings.ToLower(k) {
			case "nodeid", "accountref", "ownerepoch", "authorization", "api_key", "upstream", "headers", "worker", "endpoint", "instructions", "options", "epoch", "executionid", "requestid", "clientip", "payload", "deadline", "operation":
				return Request{}, ErrInvalidRequest
			case "previous_response_id":
				if string(v) != "null" && string(v) != `""` {
					return Request{}, ErrInvalidRequest
				}
			case "background":
				if !member(string(v), "null", "false") {
					return Request{}, ErrInvalidRequest
				}
			case "store":
				if !member(string(v), "null", "false", "true") {
					return Request{}, ErrInvalidRequest
				}
			case "messages", "input":
				return Request{}, ErrInvalidRequest
			}
			continue
		}
		// SDKs commonly send null for unset options. The projection drops
		// them; the required model and message payload are checked separately.
		if string(v) == "null" {
			continue
		}
		switch k {
		case "model":
		case "text":
			var prefs object
			if operation != Responses || json.Unmarshal(v, &prefs) != nil || !validOutputFormat(prefs["format"], true) {
				return Request{}, ErrInvalidRequest
			}
		case "prompt_cache_key", "conversation_id", "conversationId":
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
				if member(name, "include_usage", "include_obfuscation") && !member(string(flag), "true", "false", "null") {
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
			if json.Unmarshal(v, &reasoning) != nil {
				return Request{}, ErrInvalidRequest
			}
			if effort := reasoning["effort"]; len(effort) != 0 && effort[0] != '"' && string(effort) != "null" {
				return Request{}, ErrInvalidRequest
			}
		case "thinking":
			var thinking object
			if json.Unmarshal(v, &thinking) != nil {
				return Request{}, ErrInvalidRequest
			}
		case "temperature", "top_p":
			var number float64
			if json.Unmarshal(v, &number) != nil {
				return Request{}, ErrInvalidRequest
			}
		case "max_tokens", "max_completion_tokens", "max_output_tokens":
			if v[0] != '-' && (v[0] < '0' || v[0] > '9') {
				return Request{}, ErrInvalidRequest
			}
		case "stop":
			var stops []string
			if v[0] != '"' && json.Unmarshal(v, &stops) != nil {
				return Request{}, ErrInvalidRequest
			}
		case "response_format":
			if operation != ChatCompletions || !validOutputFormat(v, false) {
				return Request{}, ErrInvalidRequest
			}
		case "tools":
			if operation == ChatCompletions && !validChatTools(v) {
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
		}
	}
	if operation == ChatCompletions {
		messages, ok := objects(body["messages"], false)
		if !ok {
			return Request{}, ErrInvalidRequest
		}
		for _, msg := range messages {
			if !member(text(msg["role"]), "user", "system", "developer", "assistant", "tool") || !validMessage(msg, operation) {
				return Request{}, ErrInvalidRequest
			}
		}
	} else {
		var items []object
		hasMessage := text(body["input"]) != ""
		if raw := body["input"]; len(raw) > 0 && raw[0] == '{' {
			var item object
			if json.Unmarshal(raw, &item) != nil {
				return Request{}, ErrInvalidRequest
			}
			items = []object{item}
		} else if !hasMessage {
			var ok bool
			items, ok = objects(body["input"], false)
			if !ok {
				return Request{}, ErrInvalidRequest
			}
		}
		discovery := false
		for _, item := range items {
			if member(text(item["type"]), "tool_search_call", "tool_search_output") {
				discovery = true
				break
			}
		}
		if tools := body["tools"]; tools != nil && string(tools) != "null" && !bridge.walk(tools, "", discovery, false) {
			return Request{}, ErrInvalidRequest
		}
		if discovery {
			bridge.enableSearch(nil)
		}
		for _, item := range items {
			if !validResponseInput(item) {
				return Request{}, ErrInvalidRequest
			}
			kind := text(item["type"])

			if (kind == "tool_search_output" || kind == "additional_tools") && item["tools"] != nil && !bridge.walk(item["tools"], "", false, true) {
				return Request{}, ErrInvalidRequest
			}
			if !member(kind, "reasoning", "item_reference", "additional_tools") {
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
		if !member(text(tool["type"]), "", "function") {
			return false
		}
		fn := tool
		if inner := tool["function"]; inner != nil {
			fn = nil
			if json.Unmarshal(inner, &fn) != nil {
				return false
			}
		}
		if strings.TrimSpace(text(fn["name"])) == "" {
			return false
		}
		for key, val := range fn {
			if string(val) == "null" {
				continue
			}
			switch key {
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
			}
		}
	}
	return true
}

func validMessage(msg object, op string) bool {
	role := text(msg["role"])
	for k, v := range msg {
		if string(v) == "null" && k != "content" {
			continue
		}
		switch k {
		case "name":
			if v[0] != '"' {
				return false
			}
		case "content":
			if v[0] == '"' || string(v) == "null" && (role == "assistant" || op == Responses) {
				continue
			}
			parts, ok := objects(v, true)
			if !ok {
				return false
			}
			for _, part := range parts {
				kind := strings.TrimSpace(text(part["type"]))
				if op == ChatCompletions && member(kind, "reasoning", "reasoning_text") {
					continue
				}
				if member(kind, "image_url", "input_image", "image") {
					if !validImage(part) {
						return false
					}
					continue
				}
				if !member(kind, "input_text", "text", "output_text", "summary_text", "refusal") {
					return false
				}
				if payload := part["text"]; len(payload) != 0 && payload[0] != '"' && string(payload) != "null" {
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
			calls, ok := objects(v, true)
			content := msg["content"]
			if !ok || len(calls) == 0 && (len(content) == 0 || content[0] != '[' && text(content) == "") {
				return false
			}
			for _, call := range calls {
				var fn object
				if text(call["id"]) == "" || !member(text(call["type"]), "", "function") || json.Unmarshal(call["function"], &fn) != nil || text(fn["name"]) == "" || !validArguments(fn["arguments"]) {
					return false
				}
			}
		}
	}
	return (msg["content"] != nil || msg["tool_calls"] != nil && string(msg["tool_calls"]) != "null") && (role != "tool" || text(msg["tool_call_id"]) != "")
}

func validArguments(raw json.RawMessage) bool {
	return len(raw) == 0 || raw[0] == '"' || raw[0] == '{' || string(raw) == "null"
}

func validSearchArguments(raw []byte) bool {
	// Manager's MAX_SEARCH_ARGUMENT_BYTES applies only to serialized
	// strings. History can also contain an already decoded JSON object.
	if len(raw) > 64*1024 {
		return false
	}
	raw = bytes.TrimSpace(raw)
	return len(raw) > 0 && raw[0] == '{' && strictJSON(raw, nil)
}

func validResponseInput(item object) bool {
	if kind := item["type"]; len(kind) > 0 && kind[0] != '"' && string(kind) != "null" {
		return false
	}
	switch text(item["type"]) {
	case "", "message":
		if role := item["role"]; len(role) > 0 && role[0] != '"' && string(role) != "null" {
			return false
		}
		return member(text(item["role"]), "", "system", "developer", "user", "assistant") && validMessage(item, Responses)
	case "function_call":
		return text(item["name"]) != "" && validArguments(item["arguments"])
	case "custom_tool_call":
		return text(item["name"]) != "" && len(item["input"]) > 0 && item["input"][0] == '"'
	case "tool_search_call":
		args := item["arguments"]
		valid := len(args) > 0 && args[0] == '{' // strictJSON already checked the whole request
		if len(args) > 0 && args[0] == '"' {
			valid = validSearchArguments([]byte(text(args)))
		}
		return text(item["call_id"]) != "" && member(text(item["execution"]), "", "client") && valid
	case "tool_search_output":
		return text(item["call_id"]) != "" && member(text(item["execution"]), "", "client")
	case "additional_tools":
		return item["tools"] != nil
	case "function_call_output", "custom_tool_call_output":
		return text(item["call_id"]) != "" && len(item["output"]) != 0
	case "reasoning", "item_reference":
		return true
	default:
		return false
	}
}
