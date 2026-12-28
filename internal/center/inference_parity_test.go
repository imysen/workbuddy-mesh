package center

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
	p "workbuddymesh/internal/protocol"
)

func TestLongClientIdentifiersAndNestedTool(t *testing.T) {
	s := fixture(t)
	key := "mesh-" + token()
	runSQL(t, s, "UPDATE api_keys SET hash=?", hashText(key))
	schema := strings.Repeat(`{"items":`, 90) + `{"type":"string"}` + strings.Repeat("}", 90)
	body := `{"model":"m","input":"hi","instructions":null,"tools":[{"type":"function","name":"deep","parameters":` + schema + `}]}`
	_, raw, err := parseClientRequest(p.Responses, []byte(body))
	if err != nil {
		t.Fatal(err)
	}
	chat, err := p.ChatPayload(p.Responses, raw)
	if err != nil || !strings.Contains(string(chat), schema) {
		t.Fatalf("lost nested tool: %s %v", chat, err)
	}
	r := httptest.NewRequest("POST", "/v1/responses", strings.NewReader(body))
	r.Header.Set("Authorization", "Bearer "+key)
	for _, h := range []string{"X-Session-ID", "X-Conversation-ID", "Idempotency-Key"} {
		r.Header.Set(h, strings.Repeat("x", 512))
	}
	w := httptest.NewRecorder()
	s.infer(w, r)
	if w.Code != 503 || !strings.Contains(w.Body.String(), "unavailable") {
		t.Fatalf("expected reservation with no accounts, got %d: %s", w.Code, w.Body)
	}
	r.Header.Add("X-Session-ID", "ambiguous")
	w = httptest.NewRecorder()
	s.infer(w, r)
	if w.Code != 400 || !strings.Contains(w.Body.String(), "invalid_header") {
		t.Fatalf("duplicate session: %s", w.Body)
	}
}

func TestReplaceOpeningPreservesNonTextParts(t *testing.T) {
	replaceOpening(promptFields{}, "New.")
	m := promptFields{"content": json.RawMessage(`[{"type":"image_url","image_url":{"url":"data:image/png;base64,AA=="}},{"type":"text","text":"You are a helper. Remain."}]`)}
	replaceOpening(m, "New.")
	out := string(m["content"])
	if strings.Contains(out, `"text":null`) || !strings.Contains(out, "New. Remain.") || !strings.Contains(out, "base64,AA==") {
		t.Fatal(out)
	}
}

func TestRenewOnlyMatchingActiveExecution(t *testing.T) {
	s := fixture(t)
	now := time.Now()
	expiry := now.Add(time.Minute).UnixMilli()
	runSQL(t, s, `INSERT INTO executions(id,request,key_id,node,epoch,account,owner,model,created,deadline,state,sticky_hash,sticky_ttl) VALUES('exec','req','client','west',1,'acct',1,'m',?,?,'running','',0)`, now.UnixMilli(), expiry)
	v := p.ExecutionProgress{ExecutionID: "exec", RequestID: "req", NodeID: "west", Epoch: 1, AccountRef: "acct", OwnerEpoch: 2, Phase: "sent"}
	check := func(at time.Time, want int64) {
		t.Helper()
		s.renewExecution(context.Background(), v, at)
		var deadline int64
		if err := s.db.QueryRow("SELECT deadline FROM executions WHERE id='exec'").Scan(&deadline); err != nil || deadline != want {
			t.Fatalf("deadline %d want %d: %v", deadline, want, err)
		}
	}
	check(now, expiry)
	v.OwnerEpoch = 1
	check(now.Add(2*time.Minute), expiry)
	check(now, now.Add(5*time.Minute).UnixMilli())
	v.Phase = "streaming"
	check(now.Add(4*time.Minute), now.Add(9*time.Minute).UnixMilli())
	runSQL(t, s, "UPDATE executions SET released=? WHERE id='exec'", now.UnixMilli())
	check(now.Add(8*time.Minute), now.Add(9*time.Minute).UnixMilli())
}
