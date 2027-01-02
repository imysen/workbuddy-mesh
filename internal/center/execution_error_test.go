package center

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	p "workbuddymesh/internal/protocol"
)

func TestExecutionErrorSourceAndRetry(t *testing.T) {
	for _, tc := range []struct {
		status                     int
		code, phase, source, retry string
	}{
		{413, "upstreamRequestTooLarge", "sent", "WorkBuddy", ""},
		{413, "requestTooLarge", "before_send", "Worker", ""},
		{429, "modelLimited", "sent", "", "60"},
		{503, "credentialBusy", "before_send", "更新授权", "60"},
	} {
		raw, _ := json.Marshal(p.WorkerError{ErrorCode: tc.code, Phase: tc.phase, Message: "private-echo", RetryAfterSeconds: 60})
		rec := httptest.NewRecorder()
		writeExecutionError(rec, &http.Response{StatusCode: tc.status, Body: io.NopCloser(strings.NewReader(string(raw)))})
		var reply struct {
			Error struct{ Code, Message string }
		}
		if rec.Code != tc.status || json.Unmarshal(rec.Body.Bytes(), &reply) != nil || reply.Error.Code != tc.code || !strings.Contains(reply.Error.Message, tc.source) || strings.Contains(rec.Body.String(), "private-echo") || rec.Header().Get("Retry-After") != tc.retry {
			t.Errorf("%s: %d %v %s", tc.code, rec.Code, rec.Header(), rec.Body)
		}
	}
}
