package worker

import (
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
	"workbuddymesh/internal/protocol"
)

type ipFixture string

func (f ipFixture) RoundTrip(r *http.Request) (*http.Response, error) {
	if r.Method != "GET" || r.Body != nil || r.URL.String() != "https://myip.ipip.net/json" || len(r.Header) != 0 {
		panic("unexpected IP lookup payload")
	}
	return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(string(f)))}, nil
}

func TestEgressReport(t *testing.T) {
	lookup := func(body string) *protocol.Egress {
		return lookupEgress(t.Context(), &http.Client{Transport: ipFixture(body)})
	}
	e := lookup(`{"ret":"ok","data":{"ip":"203.0.113.8","location":["中国","北京","北京","","电信"]}}`)
	raw, err := base64.RawURLEncoding.DecodeString(machineHeader(e))
	var m protocol.Machine
	if err != nil || json.Unmarshal(raw, &m) != nil || m.Egress == nil || m.Egress.Location != "中国 北京" || m.Egress.ISP != "电信" || m.Egress.IP != "203.0.113.8" || m.Egress.CheckedAt.IsZero() {
		t.Fatal("missing or incorrect egress")
	}
	for _, bad := range []string{`<html>unavailable</html>`, `{"ret":"error"}`, `{"ret":"ok","data":{"ip":"10.0.0.2"}}`, `{"ret":"ok","data":{"ip":"100.64.0.1"}}`, `{"ret":"ok","data":{"ip":"127.0.0.1"}}`, `{"ret":"ok","data":{"ip":"203.0.113.8","location":["foo\nbar"]}}`, strings.Repeat(" ", 4096) + `{"ret":"ok","data":{"ip":"203.0.113.8"}}`} {
		if lookup(bad) != nil {
			t.Fatal("accepted bad lookup")
		}
	}
}
