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

type lookupFunc func(*http.Request) (*http.Response, error)

func (f lookupFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestEgressIPv4BeforeIPv6(t *testing.T) {
	for _, tc := range []struct{ v4, v6, want, order string }{
		{"203.0.113.8", "2001:db8::1", "203.0.113.8", "4"},
		{"", "2001:db8::1", "2001:db8::1", "46"},
		{"192.168.0.1", "2001:db8::1", "2001:db8::1", "46"},
		{"2001:db8::2", "2001:db8::1", "2001:db8::1", "46"},
		{"", "203.0.113.1", "", "46"},
	} {
		order := ""
		client := func(family, ip string) *http.Client {
			return &http.Client{Transport: lookupFunc(func(r *http.Request) (*http.Response, error) {
				order += family
				if ip == "" {
					return nil, io.ErrUnexpectedEOF
				}
				return ipFixture(`{"ret":"ok","data":{"ip":"` + ip + `"}}`).RoundTrip(r)
			})}
		}
		e := preferredEgress(t.Context(), client("4", tc.v4), client("6", tc.v6))
		if order != tc.order || (e == nil) != (tc.want == "") || e != nil && e.IP != tc.want {
			t.Fatalf("unexpected lookup order %s or address for %+v", order, tc)
		}
	}
}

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
