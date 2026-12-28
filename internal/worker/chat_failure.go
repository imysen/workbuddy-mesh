package worker

import (
	"net/http"
	"regexp"
	"strings"
	"time"
	p "workbuddymesh/internal/protocol"
)

// Match 2API upstream/client.go on the chat path only. Preserve the provider's
// scope; never copy a provider error body (which may quote input) into receipts.
// 2API v1.28.18 upstream/client.go ParseRateReset, domestic timezone.
var chatReset = regexp.MustCompile(`(?i)(?:将在\s*(\d{4}-\d{2}-\d{2} \d{2}:\d{2}:\d{2})(?:\s*utc\+8)?\s*重置|reset at\s+(\d{4}-\d{2}-\d{2} \d{2}:\d{2}:\d{2}))`)

func chatRetry(res *http.Response, e *p.ChatError, o *p.ExecutionOptions) failure {
	f := retryDelay(res, classifyChat(res, e))
	if f.code == "modelLimited" {
		if m := chatReset.FindStringSubmatch(e.Message); len(m) == 3 {
			if reset, err := time.ParseInLocation(wallTime, m[1]+m[2], cnZone); err == nil {
				if d := time.Until(reset); d > 0 && d < 2147483647*time.Second {
					f.wait = int((d + time.Second - 1) / time.Second)
				}
			}
		}
		if f.wait == 0 && o == nil {
			f.wait = 60
		}
	}
	return f
}

func classifyChat(res *http.Response, e *p.ChatError) failure {
	// A gateway can return HTML or echo unrelated business codes in its 413.
	// The rejection is specific to the request, not to the account or model.
	if res.StatusCode == http.StatusRequestEntityTooLarge {
		return failure{"upstreamRequestTooLarge", res.StatusCode, 0}
	}
	code, msg := e.Code, e.Message
	if code == 11140 && e.HasMessage("request illegal") {
		msg = "request illegal"
	}
	f := classifyResponse(res, code, msg)
	if terminalAuth(f.code) || f.code == "gatewayAuth" || f.code == "authorizationRequired" || f.code == "quotaExhausted" {
		return f
	}
	if f.code == "modelLimited" {
		return failure{"modelLimited", 429, 0}
	}
	if res.StatusCode == 401 || res.StatusCode == 403 {
		return f
	}
	status := res.StatusCode
	switch {
	case (status == 429 || status == 200) && code == 14018:
		return failure{"quotaExhausted", 429, 0}
	case (status == 429 || status == 200) && code == 6004:
		return failure{"modelLimited", 429, 0}
	case code == 14003:
		return failure{"modelBusy", 503, 10}
	case code == 11134 || (status == 429 || status == 200) && (code == 6020 || code == 6021):
		return failure{"upstreamBusy", 503, 0}
	}
	if strings.Contains(msg, "queue.full") || strings.Contains(msg, "queue.waiting") || strings.Contains(msg, "model provider is temporarily unavailable") {
		return failure{"upstreamBusy", 503, 0}
	}
	if strings.Contains(msg, "model busy") {
		return failure{"modelBusy", 503, 10}
	}
	if status == 429 || status == 200 && (code == 429 || code == 6000) {
		return failure{"modelLimited", 429, 0}
	}
	if status == 400 || status == 404 {
		if code == 11158 || strings.Contains(msg, "is not allowed for user type") {
			return failure{"modelUnavailable", 400, 0}
		}
		if code == 11102 || strings.Contains(msg, "service info not found") {
			return failure{"modelMissing", 400, 0}
		}
	}
	switch code {
	case 11101, 11129, 11152, 11133:
		return failure{"badParams", 400, 0}
	case 11115:
		return failure{"promptTooLong", 400, 0}
	case 11135:
		return failure{"invalidImage", 400, 0}
	case 11148:
		return failure{"toolMismatch", 400, 0}
	case 11151:
		return failure{"emptyContent", 400, 0}
	}
	if res.StatusCode == 400 || res.StatusCode == 422 ||
		strings.Contains(msg, "unmarshal chat params failed") || strings.Contains(msg, "prompt is too long") {
		return failure{"badParams", 400, 0}
	}
	return f
}
