package protocol

import (
	"bytes"
	"encoding/json"
	"errors"
)

var ErrInvalidResponse = errors.New("推理响应不符合请求协议")

func failed(body object) bool {
	return body["error"] != nil && string(body["error"]) != "null" ||
		member(text(body["type"]), "error", "response.failed", "response.incomplete", "response.cancelled") ||
		member(text(body["status"]), "failed", "incomplete", "cancelled")
}

// ParseResponse 校验非流式推理结果。HTTP 200 和合法 JSON 均不足以判定成功。
func ParseResponse(operation string, payload []byte) (*Usage, error) {
	if len(payload) > MaxResponseBytes {
		return nil, ErrTooLarge
	}
	if !member(operation, ChatCompletions, Responses) {
		return nil, ErrInvalidRequest
	}
	var body object
	if !strictJSON(payload, nil) || json.Unmarshal(payload, &body) != nil || body == nil {
		return nil, ErrInvalidResponse
	}
	usage, err := usageOf(operation, body["usage"])
	if err != nil {
		return nil, err
	}
	if failed(body) {
		return usage, ErrUpstream
	}
	if operation == Responses {
		if text(body["status"]) != "completed" {
			return usage, ErrIncomplete
		}
	} else {
		choices, ok := objects(body["choices"], false)
		if !ok {
			return usage, ErrInvalidResponse
		}
		for _, choice := range choices {
			if text(choice["finish_reason"]) == "" {
				return usage, ErrIncomplete
			}
		}
	}
	return usage, nil
}

func usageOf(op string, raw json.RawMessage) (*Usage, error) {
	if len(raw) == 0 || bytes.Equal(raw, []byte("null")) {
		return nil, nil
	}
	var fields object
	if json.Unmarshal(raw, &fields) != nil {
		return nil, ErrInvalidResponse
	}
	input, output := "input_tokens", "output_tokens"
	if op == ChatCompletions {
		input, output = "prompt_tokens", "completion_tokens"
	}
	u := &Usage{}
	if src := fields[input]; src != nil && json.Unmarshal(src, &u.InputTokens) != nil {
		return nil, ErrInvalidResponse
	}
	if src := fields[output]; src != nil && json.Unmarshal(src, &u.OutputTokens) != nil {
		return nil, ErrInvalidResponse
	}
	var details struct {
		Cached *int64 `json:"cached_tokens"`
	}
	if raw := fields[input+"_details"]; raw != nil {
		_ = json.Unmarshal(raw, &details)
	}
	if details.Cached == nil {
		_ = json.Unmarshal(fields["prompt_cache_hit_tokens"], &details.Cached)
	}
	if details.Cached != nil && *details.Cached >= 0 && (u.InputTokens == nil || *details.Cached <= *u.InputTokens) {
		u.CachedTokens = details.Cached
	}
	if src := fields["credits"]; src != nil && json.Unmarshal(src, &u.Credits) != nil {
		// A numeric JSON decimal must not go through float64 before billing.
		value := string(src)
		if !ValidCredits(value) {
			return nil, ErrInvalidResponse
		}
		u.Credits = &value
	}
	if u.Validate() != nil {
		return nil, ErrInvalidResponse
	}
	if *u == (Usage{}) {
		return nil, nil
	}
	return u, nil
}

// 供应商可分多次上报累计用量。不能相加、覆盖已知值为 null 或用 0 填充未知值。
func mergeUsage(prev, next *Usage) *Usage {
	if next == nil {
		return prev
	}
	if prev == nil {
		return next
	}
	result := *prev
	if next.InputTokens != nil {
		result.InputTokens = next.InputTokens
	}
	if next.OutputTokens != nil {
		result.OutputTokens = next.OutputTokens
	}
	if next.CachedTokens != nil {
		result.CachedTokens = next.CachedTokens
	}
	if result.CachedTokens != nil && result.InputTokens != nil && *result.CachedTokens > *result.InputTokens {
		result.CachedTokens = nil
	}
	if next.Credits != nil {
		result.Credits = next.Credits
	}
	return &result
}
