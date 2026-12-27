package protocol

import (
	"bytes"
	"encoding/json"
	"errors"
	"math/big"
	"strconv"
	"strings"
)

var ErrInvalidResponse = errors.New("推理响应不符合请求协议")

var ErrEmptyReasoning = errors.New("上游只有思考内容，没有正文或工具调用")

func responseTerminal(body object) (bool, error) {
	switch text(body["status"]) {
	case "incomplete":
		var d object
		if !hasResponseError(body) && json.Unmarshal(body["incomplete_details"], &d) == nil && member(text(d["reason"]), "max_output_tokens", "content_filter") {
			return true, nil
		}
	case "failed":
		var d object
		if json.Unmarshal(body["error"], &d) == nil && text(d["code"]) == "empty_reasoning_only" {
			return true, ErrEmptyReasoning
		}
	}
	return false, nil
}

func hasResponseError(body object) bool {
	return body["error"] != nil && string(body["error"]) != "null"
}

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
	if operation == Responses {
		if done, e := responseTerminal(body); done {
			return usage, e
		}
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

// Provider JSON can encode a small debit as 1e-7. The ledger accepts
// decimal strings only. Never round an unrepresentable charge to zero.
func providerCredit(value string) string {
	if ValidCredits(value) {
		return value
	}
	i := strings.IndexAny(value, "eE")
	if i < 1 || len(value) > 80 || !json.Valid([]byte(value)) {
		return ""
	}
	exp, err := strconv.Atoi(value[i+1:])
	if err != nil || exp < -100 || exp > 100 {
		return ""
	}
	n, ok := new(big.Rat).SetString(value)
	if !ok || n.Sign() < 0 {
		return ""
	}
	places, exact := n.FloatPrec()
	if !exact || places > 18 {
		return ""
	}
	s := n.FloatString(places)
	if !ValidCredits(s) {
		return ""
	}
	return s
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
	// 2API usage.go: a placeholder zero must not mask a later positive alias.
	nested := func(section string) json.RawMessage {
		var v object
		_ = json.Unmarshal(fields[section], &v)
		return v["cached_tokens"]
	}
	for _, value := range []json.RawMessage{nested("prompt_tokens_details"), fields["prompt_cache_hit_tokens"], fields["cache_read_input_tokens"], fields["cached_tokens"], nested("input_tokens_details")} {
		var n *int64
		if json.Unmarshal(value, &n) == nil && n != nil && *n >= 0 && (u.InputTokens == nil || *n <= *u.InputTokens) {
			u.CachedTokens = n
			if *n > 0 {
				break
			}
		}
	}
	// WorkBuddy uses credit. Mesh receipts and older Workers use credits.
	// Preserve decimal digits; missing usage never means free.
	src := fields["credit"]
	if src == nil || string(src) == "null" {
		src = fields["credits"]
	}
	if src != nil && string(src) != "null" {
		value := string(src)
		if src[0] == '"' && json.Unmarshal(src, &value) != nil {
			return nil, ErrInvalidResponse
		}
		value = providerCredit(value)
		if value == "" {
			// Ignore unusable optional provider metadata rather than losing a valid reply.
			if fields["credit"] == nil {
				return nil, ErrInvalidResponse
			}
		} else {
			u.Credits = &value
		}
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
	if next.CachedTokens != nil && (*next.CachedTokens > 0 || result.CachedTokens == nil) {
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
