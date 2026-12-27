package center

import (
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
	p "workbuddymesh/internal/protocol"
)

func TestCreditFromChatToLedger(t *testing.T) {
	s := fixture(t)
	now := time.Now().UTC()
	a, err := acquireTest(s, grantFor("west"), now)
	if err != nil {
		t.Fatal(err)
	}
	observed := now.Add(-time.Second)
	info := p.Account{AccountRef: a.AccountRef, OwnerEpoch: 1, State: "ready", Capacity: 1, Models: []string{"m"}, QuotaObservedAt: &observed, Packages: []p.Package{quotaBatch("pkg", "1", nil)}}
	snap := p.Snapshot{NodeID: "west", Epoch: 1, Sequence: 2, GeneratedAt: now, State: "ready", Capacity: 1, Models: info.Models, Accounts: []p.Account{info}}
	post := func(want int) {
		t.Helper()
		r := httptest.NewRequest("POST", "/internal/v1/snapshots", strings.NewReader(jsonText(snap)))
		r.Header.Set("Content-Type", "application/json")
		r.TLS = &tls.ConnectionState{PeerCertificates: []*x509.Certificate{{Subject: pkix.Name{CommonName: "west"}, IPAddresses: []net.IP{net.ParseIP("10.77.61.2")}, NotAfter: now.Add(time.Hour), Raw: []byte("west")}}}
		w := httptest.NewRecorder()
		s.snapshot(w, r)
		if w.Code != want {
			t.Fatalf("snapshot %d want %d %s", w.Code, want, w.Body.String())
		}
	}
	post(204)
	for _, op := range []string{p.ChatCompletions, p.Responses} {
		for _, stream := range []bool{false, true} {
			for _, field := range []string{"credit", "credits"} {
				id := fmt.Sprintf("id%t%s%d", stream, field, len(op))
				in := p.ExecutionRequest{RequestID: "req" + id, ExecutionID: "exec" + id, Operation: op}
				_, err = s.reserve(httptest.NewRequest("POST", "/", nil), "client", "m", &in)
				if err != nil {
					t.Fatal(err)
				}
				q := map[string]any{"model": "m", "stream": stream}
				if op == p.Responses {
					q["input"] = "hello"
				} else {
					q["messages"] = []map[string]string{{"role": "user", "content": "hello"}}
				}
				in.Payload, _ = json.Marshal(q)
				events := "data: {\"choices\":[{\"delta\":{\"content\":\"hi\"},\"finish_reason\":\"stop\"}]}\n\ndata: {\"choices\":[],\"usage\":{\"prompt_tokens\":100,\"completion_tokens\":5,\"" + field + "\":0.125}}\n\ndata: [DONE]\n\n"
				res, err := p.ConvertChat(t.Context(), &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"text/event-stream"}}, Body: io.NopCloser(strings.NewReader(events))}, in)
				if err != nil {
					t.Fatal(err)
				}
				var u *p.Usage
				if stream {
					u, err = p.RelaySSE(op, res.Body, func([]byte) error { return nil })
				} else {
					body, _ := io.ReadAll(res.Body)
					u, err = p.ParseResponse(op, body)
				}
				res.Body.Close()
				if err != nil {
					t.Fatal(err)
				}
				rec := p.ExecutionReceipt{NodeID: in.NodeID, AccountRef: in.AccountRef, ActualAccountRef: &in.AccountRef, OwnerEpoch: in.OwnerEpoch, Epoch: in.Epoch, ExecutionID: in.ExecutionID, RequestID: in.RequestID, Phase: "finished", Outcome: "succeeded", FinishedAt: now, Usage: u}
				err = s.write(httptest.NewRequest("POST", "/", nil), func(tx *sql.Tx) error { _, e := applyReceipt(tx, rec); return e })
				if err != nil {
					t.Fatal(err)
				}
				var settlement, amt string
				var ip, ot int
				err = s.db.QueryRow("SELECT settlement,coalesce(credits,'NULL'),input_tokens,output_tokens FROM executions WHERE id=?", in.ExecutionID).Scan(&settlement, &amt, &ip, &ot)
				if err != nil {
					t.Fatal(err)
				}
				if settlement != "confirmed" || amt != "0.125" || ip != 100 || ot != 5 {
					t.Fatal(op, stream, field, settlement, amt, ip, ot)
				}
			}
		}
	}
}
