package protocol

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestSharedReceipt(t *testing.T) {
	raw, err := os.ReadFile("../../testdata/contracts/receipt.json")
	if err != nil {
		t.Fatal(err)
	}
	var worker, center ExecutionReceipt
	if err := Decode(raw, &worker); err != nil {
		t.Fatal(err)
	}
	wire, err := json.Marshal(worker)
	if err != nil {
		t.Fatal(err)
	}
	if err := Decode(wire, &center); err != nil || !reflect.DeepEqual(worker, center) {
		t.Fatal("receipt changed in transit", err)
	}
	if center.Usage == nil || center.Usage.OutputTokens == nil || *center.Usage.OutputTokens != 0 || center.Usage.Credits != nil {
		t.Fatal("lost distinction between 0 and unknown")
	}
	for _, change := range [][2]string{
		{`"ownerEpoch":3,`, ``}, {`"ownerEpoch":3`, `"ownerEpoch":0`},
		{`"errorCode":null`, `"errorCode":"raw error"`}, {`,"errorCode":null`, ``},
		{`"accountRef":"acct-a"`, `"accountRef":"acct-b","accountRef":"acct-a"`},
		{`"actualAccountRef":"acct-a"`, `"actualAccountRef":null`}, {`"phase":"finished"`, `"phase":"streaming"`},
		{`"credits":null`, `"credits":"1e3"`}, {`"credits":null`, `"credits":10`}, {`,"credits":null`, ``},
		{`"usage":`, `"usage":{"outputTokens":1,"OutputTokens":2},"unknown":`},
		{`"outputTokens":0`, `"outputTokens":-1`}, {`"epoch":2`, `"Epoch":2`},
	} {
		bad := bytes.Replace(wire, []byte(change[0]), []byte(change[1]), 1)
		if bytes.Equal(bad, wire) || Decode(bad, &center) == nil {
			t.Errorf("failed to reject change to %s", change[0])
		}
		if !reflect.DeepEqual(worker, center) {
			t.Fatal("failed decode mutated a prior receipt")
		}
	}
	wrongAccount := "acct-b"
	center.ActualAccountRef = &wrongAccount
	wire, err = json.Marshal(center)
	if err != nil || Decode(wire, &worker) != nil || *worker.ActualAccountRef != wrongAccount {
		t.Fatal("account mismatch evidence must reach reconciliation")
	}
}

func TestExecutionAndAuthorization(t *testing.T) {
	now := time.Now().UTC()
	ex := ExecutionRequest{ExecutionID: "exec", RequestID: "req", NodeID: "node", Epoch: 1, OwnerEpoch: 2, AccountRef: "acct", Deadline: now, Operation: ChatCompletions, Payload: json.RawMessage(`{"model":"m","messages":[{"role":"user","content":"hi"}]}`)}
	if ex.Validate() != nil {
		t.Fatal("structural validation must not depend on clock")
	}
	ex.Operation = "chat.invalid"
	if ex.Validate() == nil {
		t.Fatal("accepted unknown operation")
	}
	ex.Operation = Responses
	if ex.Validate() == nil {
		t.Fatal("accepted Chat payload on Responses endpoint")
	}
	p := AuthorizationProgress{AuthorizationID: "auth", NodeID: "worker", Status: "pending", ExpiresAt: now, VerificationURI: "https://www.workbuddy.cn/login?state=example"}
	if err := p.Validate(); err != nil {
		t.Fatal(err)
	}
	for _, status := range []string{"expired", "denied", "failed", "authorized"} {
		p.Status = status
		if status == "authorized" {
			p.AccountRef = "account"
		}
		p.VerificationURI = "https://www.workbuddy.cn/login?state=example"
		if p.Validate() == nil {
			t.Fatal("terminal state retained QR URL", status)
		}
		p.VerificationURI = ""
		if err := p.Validate(); err != nil {
			t.Fatal(err)
		}

	}
	id := strings.Repeat("a", 64)
	claim := OwnershipRequest{NodeID: "worker", Epoch: 1, IdentityTag: id, AuthorizationID: "auth"}
	if claim.Validate() != nil {
		t.Fatal("initial claim rejected")
	}
	claim.AccountRef = "acct"
	if claim.Validate() == nil {
		t.Fatal("accepted accountRef without ownerEpoch")
	}
	claim.OwnerEpoch = 2
	if claim.Validate() != nil {
		t.Fatal("reauthorization rejected")
	}
	claim.AuthorizationID = ""
	if claim.Validate() != nil {
		t.Fatal("lease renewal rejected")
	}
}

func TestQuotaSnapshots(t *testing.T) {
	now := time.Now().UTC()
	acct := Account{AccountRef: "acct", OwnerEpoch: 1, State: "ready", Models: []string{"m"}, Capacity: 1}
	acct.Packages = []Package{}
	if acct.Validate() == nil {
		t.Fatal("empty observed quota requires observation time")
	}
	acct.QuotaObservedAt = &now
	s := Snapshot{NodeID: "worker", Epoch: 1, Sequence: 1, GeneratedAt: now, State: "ready", Models: acct.Models, Accounts: []Account{acct}}
	if err := s.Validate(); err != nil {
		t.Fatal(err)
	}
	s.GeneratedAt = now.Add(-time.Second)
	if s.Validate() == nil {
		t.Fatal("future quota observation accepted")
	}
	s.GeneratedAt = now
	s.Accounts = append(s.Accounts, acct)
	if s.Validate() == nil {
		t.Fatal("duplicate account snapshot accepted")
	}
	var p Policy
	if err := Decode([]byte(`{"version":1,"strategy":"earliest_expiry","stickySeconds":0,"snapshotTtlSeconds":60,"quotaTtlSeconds":600}`), &p); err != nil {
		t.Fatal("valid policy rejected")
	}
}

func TestRequestBoundaries(t *testing.T) {
	chat := `{"model":"m","messages":[{"role":"user","content":"hi"}],"stream":true,"temperature":2,"tools":[{"type":"function","function":{"name":"get_time","parameters":{"type":"object"}}}]}`
	if req, err := ValidateRequest(ChatCompletions, []byte(chat)); err != nil || req.Model != "m" || !req.Stream {
		t.Fatal("valid chat rejected", err)
	}
	for _, raw := range []string{
		`{"model":"m","input":"hi","store":false,"background":false}`,
		`{"model":"m","input":[{"type":"message","role":"user","content":[{"type":"input_text","text":"hi"}]}],"tools":[{"type":"function","name":"lookup"}]}`,
	} {
		if _, err := ValidateRequest(Responses, []byte(raw)); err != nil {
			t.Fatal(err)
		}
	}
	for _, field := range []string{`"nodeId":"worker"`, `"accountRef":"acct"`, `"upstream":"https://example.invalid"`, `"authorization":"private"`, `"api_key":"private"`, `"ownerEpoch":2`, `"stream":null`, `"model":"m2"`, `"store":true`, `"background":true`, `"previous_response_id":null`, `"tools":[{"type":"namespace","name":"broken","tools":[{"type":"function"}]}]`, `"temperature":2.1`, `"messages":[]`, `"input":"duplicate"`} {
		payload := []byte(`{"model":"m","input":"hi",` + field + `}`)
		if _, err := ValidateRequest(Responses, payload); !errors.Is(err, ErrInvalidRequest) {
			t.Error("accepted forbidden request member", field)
		}
	}
	for _, raw := range []string{`{"model":"m","messages":[]}`, `{"model":"m","messages":[{"role":"user","role":"assistant","content":"hi"}]}`, chat + ` {}`, `{"model":"m","messages":[{"role":"unsupported","content":"hi"}]}`} {
		if _, err := ValidateRequest(ChatCompletions, []byte(raw)); err == nil {
			t.Error("accepted invalid messages")
		}
	}
	if _, err := ValidateRequest(Responses, make([]byte, MaxRequestBytes+1)); !errors.Is(err, ErrTooLarge) {
		t.Fatal("missing request bound")
	}
}

func TestDomesticQRLoginOnly(t *testing.T) {
	const link = "https://www.workbuddy.cn/login?state=state_1"
	for _, raw := range []string{link, "https://copilot.tencent.com/login?platform=workbuddy&state=state_1"} {
		if LoginState(raw) != "state_1" {
			t.Errorf("rejected domestic QR: %s", raw)
		}
	}
	for _, raw := range []string{
		"http://www.workbuddy.cn/login?state=x", "https://www.workbuddy.cn.invalid/login?state=x", "https://evil@www.workbuddy.cn/login?state=x", "https://www.workbuddy.cn:444/login?state=x", "https://www.workbuddy.cn/login/callback?state=x", "https://www.workbuddy.cn/login?state=", "https://www.workbuddy.cn/login?code=x", link + "&state=other", link + "#abc", link + "&access_token=abc", link + "&RefreshToken=abc", link + "&pass%77ord=secret", link + "&token=abc", link + strings.Repeat("z", 2201),
	} {
		if LoginState(raw) != "" {
			t.Error("accepted an invalid login URL")
		}
	}
	var progress AuthorizationProgress
	if Decode([]byte(`{"authorizationId":"a","nodeId":"west","status":"pending","expiresAt":"2028-01-01T00:00:00Z","verificationUri":"`+link+`","userCode":"1234"}`), &progress) == nil {
		t.Error("unexpected manual code field accepted")
	}
}
