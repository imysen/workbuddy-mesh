package center

import (
	"bytes"
	"encoding/json"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"
	p "workbuddymesh/internal/protocol"
)

func TestPromptRulesThroughWorkerConversion(t *testing.T) {
	chat := `{"model":"m","stream":true,"messages":[{"role":"system","content":[{"type":"text","text":"You are a helper. Keep this."}]},{"role":"developer","content":"dev"},{"role":"user","content":"old"},{"role":"assistant","content":"answer"},{"role":"user","name":"client","content":"new"},{"role":"assistant","content":null,"tool_calls":[{"type":"function","id":"c","function":{"name":"f","arguments":"{}"}}]},{"role":"tool","tool_call_id":"c","content":"result"}]}`
	responses := `{"model":"m","instructions":"You are a helper. Keep this.","input":[{"role":"developer","content":"dev"},{"role":"user","content":"old"},{"role":"user","content":"new"},{"type":"function_call","name":"f","call_id":"c","arguments":"{}"},{"type":"function_call_output","call_id":"c","output":"result"}]}`
	rules := requestPolicy{Mode: "append", Prompt: "extra", ReplaceIdentity: true, Identity: "New role.", History: 1, StripNames: true}
	for op, body := range map[string]string{p.ChatCompletions: chat, p.Responses: responses} {
		_, raw, err := parseClientRequest(op, []byte(body))
		if err != nil {
			t.Fatal(op, err)
		}
		same, err := (requestPolicy{Mode: "passthrough"}).apply(op, raw)
		if err != nil || !bytes.Equal(raw, same) {
			t.Fatal("passthrough changed payload")
		}
		payload, err := rules.apply(op, raw)
		if err != nil {
			t.Fatal(op, err)
		}
		out, err := p.ChatPayload(op, payload)
		if err != nil {
			t.Fatal(op, err)
		}
		var req struct{ Messages []promptFields }
		if json.Unmarshal(out, &req) != nil || len(req.Messages) != 6 {
			t.Fatal("incorrect number of messages", op)
		}
		for i, role := range []string{"system", "system", "system", "user", "assistant", "tool"} {
			if promptText(req.Messages[i]["role"]) != role {
				t.Fatal("order", op, i)
			}
		}
		for _, want := range []string{"New role. Keep this.", "dev", "extra", "new", `"name":"f"`, `"tool_call_id":"c"`} {
			if !strings.Contains(string(out), want) {
				t.Fatal(op, want)
			}
		}
		if strings.Contains(string(out), `"old"`) || strings.Contains(string(out), `"client"`) {
			t.Fatal("stale or identifying field")
		}
		replaced, err := (requestPolicy{Mode: "replace", Prompt: "only"}).apply(op, raw)
		if err != nil || !bytes.Contains(replaced, []byte(`"only"`)) || bytes.Contains(replaced, []byte("Keep this")) || !bytes.Contains(replaced, []byte(`"dev"`)) {
			t.Fatal("system replacement")
		}
	}
	for _, body := range []string{`{"model":"m","input":"a","instructions":42}`, `{"model":"m","input":"a","instructions":"a","instructions":"b"}`, `{"model":"m","input":"a","instructions":"a","nodeId":"x"}`, `{"model":"m","input":"","instructions":"a"}`} {
		if _, _, err := parseClientRequest(p.Responses, []byte(body)); err == nil {
			t.Fatal("invalid instructions accepted")
		}
	}
	_, raw, err := parseClientRequest(p.Responses, []byte(`{"model":"m","input":"hello","instructions":"Be concise"}`))
	if err != nil || !strings.Contains(string(raw), `"role":"user"`) {
		t.Fatal("string input")
	}
	split := []byte(`{"model":"m","input":[{"type":"function_call","name":"f","call_id":"c","arguments":"{}"},{"role":"user","content":"new"},{"type":"function_call_output","call_id":"c","output":"result"}]}`)
	cut, err := rules.apply(p.Responses, split)
	if err != nil {
		t.Fatal(err)
	}
	sent, err := p.ChatPayload(p.Responses, cut)
	if err != nil || bytes.Contains(sent, []byte("result")) || !bytes.Contains(sent, []byte("new")) {
		t.Fatal("orphaned output forwarded or valid history lost", err)
	}
}

func TestResponsesInstructionsAndSingleInput(t *testing.T) {
	for instructions, want := range map[string]bool{
		`null`: false, `[{"type":"input_text","text":"Be "},{"text":"brief."}]`: true,
	} {
		_, raw, err := parseClientRequest(p.Responses, []byte(`{"model":"m","input":{"content":"hello"},"instructions":`+instructions+`}`))
		if err != nil {
			t.Fatal(err)
		}
		raw, err = (requestPolicy{Mode: "append", Prompt: "extra"}).apply(p.Responses, raw)
		if err != nil {
			t.Fatal(err)
		}
		sent, err := p.ChatPayload(p.Responses, raw)
		if err != nil || strings.Contains(string(sent), "Be brief.") != want || !strings.Contains(string(sent), "extra") || !strings.Contains(string(sent), "hello") {
			t.Fatal("lost prompt or single Responses item", string(sent), err)
		}
	}
}

func TestRequestPolicyHotUpdate(t *testing.T) {
	s := fixture(t)
	b := browser{t: t, h: s.web(), origin: s.cfg.Origin}
	var ss session
	b.call("GET", "/session", "", 200, &ss)
	pass := token()
	if err := InitAdmin(s.cfg.DataDir, []byte(pass)); err != nil {
		t.Fatal(err)
	}
	b.csrf = ss.CSRF
	b.call("POST", "/session", jsonText(map[string]string{"password": pass}), 200, &ss)
	b.csrf = ss.CSRF
	const path = "/settings/requests"
	var rules requestPolicy
	b.call("GET", path, "", 200, &rules)
	if rules.Mode != "passthrough" || rules.History != 0 || rules.Version != 1 {
		t.Fatal("bad defaults")
	}
	rules.Mode = "replace"
	b.call("PUT", path, jsonText(rules), 400, nil)
	rules.Prompt = "private test instruction"
	rules.Blocked = []string{"cn:M", "m"}
	before := jsonText(rules)
	b.call("PUT", path, before, 200, &rules)
	b.call("PUT", path, before, 409, nil)
	if rules.Version != 2 || !slices.Equal(rules.Blocked, []string{"m"}) {
		t.Fatal("expected normalized model")
	}
	if strings.Contains(b.call("GET", "/audit", "", 200, nil).Body.String(), rules.Prompt) {
		t.Fatal("prompt leaked in audit")
	}
	b.call("POST", "/keys", `{"name":"other","models":["cn:m"]}`, 400, nil)
	s.catalogCache = catalogView{Models: []string{"cn:m", "other"}, Source: "upstream"}
	s.catalogAttempt = time.Now()
	var view catalogView
	b.call("GET", "/models/catalog", "", 200, &view)
	if !slices.Equal(view.Models, []string{"other"}) {
		t.Fatal("cached catalog bypassed block")
	}
	key := "mesh-" + token()
	runSQL(t, s, `UPDATE api_keys SET hash=? WHERE id='client'`, hashText(key))
	runSQL(t, s, `UPDATE nodes SET version='v1.0.0'`)
	now := time.Now().UTC()
	acct := p.Account{AccountRef: "a", OwnerEpoch: 1, State: "ready", Capacity: 1, Models: []string{"m"}, QuotaObservedAt: &now, Packages: []p.Package{quotaBatch("p", "1", nil)}}
	runSQL(t, s, `INSERT INTO accounts(ref,node,tag,owner,epoch,lease,enabled,present,generated,info) VALUES('a','west','a',1,1,?,1,1,?,?)`, now.Add(time.Minute).UnixMilli(), now.UnixMilli(), jsonText(acct))
	call := func(method, path, body string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, path, strings.NewReader(body))
		r.Header.Set("Authorization", "Bearer "+key)
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		b.h.ServeHTTP(w, r)
		return w
	}
	if w := call("GET", "/v1/models", ""); w.Code != 200 || !strings.Contains(w.Body.String(), `"data":[]`) {
		t.Fatal("blocked model visible")
	}
	if w := call("POST", "/v1/responses", `{"model":"m","input":"hello"}`); w.Code != 403 || !strings.Contains(w.Body.String(), "model_blocked") {
		t.Fatal("old key bypassed block", w.Code)
	}
	rules.Blocked = []string{}
	b.call("PUT", path, jsonText(rules), 200, &rules)
	if w := call("GET", "/v1/models", ""); !strings.Contains(w.Body.String(), `"id":"m"`) {
		t.Fatal("model failed to reappear")
	}
	b.call("GET", "/models/catalog", "", 200, &view)
	if len(view.Models) != 2 {
		t.Fatal("cached catalog was mutated")
	}
}
