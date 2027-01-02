package worker

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"
	p "workbuddymesh/internal/protocol"
)

func profileClient(t *testing.T, user, profile string) *workBuddy {
	t.Helper()
	return &workBuddy{client: &http.Client{Transport: lookupFunc(func(r *http.Request) (*http.Response, error) {
		var body string
		switch r.URL.Path {
		case "/v2/plugin/auth/token", "/v2/plugin/auth/token/refresh":
			body = `{"code":0,"data":{"accessToken":"test-only","refreshToken":"test-only-refresh","expiresIn":3600}}`
		case "/v2/plugin/login/account":
			body = `{"code":0,"data":` + user + `}`
		case "/console/account":
			if r.URL.String() != workOrigin+"/console/account" || r.Method != "GET" || r.Header.Get("Authorization") == "" || r.Header.Get("X-Refresh-Token") != "" || r.Header.Get("X-User-Id") != "" {
				t.Fatal("unexpected profile request")
			}
			body = profile
		default:
			t.Fatal("unexpected request")
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body))}, nil
	})}}
}

func TestScanAndRotationNames(t *testing.T) {
	for _, tc := range []struct{ user, want string }{
		{`{"uid":"A","nickname":" 示例 🌻 ","phoneNumber":"123****0000","loginType":"wechat"}`, "示例 🌻"},
		{`{"uid":"A","nickname":"示例","phoneNumber":"123****0000","loginType":"phone"}`, "123****0000"},
		{`{"uid":"A","phoneNumber":"123****0000"}`, "123****0000"},
		{`{"uid":"A","nickname":42}`, ""},
		{`{"uid":"A","nickname":"A"}`, ""},
		{`{"uid":"A","nickname":"x\u202ey"}`, ""},
	} {
		w := profileClient(t, tc.user, "")
		c, f := w.Poll(t.Context(), []byte("sample"))
		if f.code != "" || c == nil || c.Nickname != tc.want || c.Subject != "A" {
			t.Fatal("unexpected login identity")
		}
		fresh, f := w.Refresh(t.Context(), *c)
		if f.code != "" || fresh.Nickname != tc.want {
			t.Fatal("name lost on refresh")
		}
	}
}

func TestManualNameSync(t *testing.T) {
	for _, tc := range []struct{ body, want string }{
		{`{"code":0,"data":{"uid":"A","nickname":"示例"}}`, "示例"},
		{`{"uid":"A","nickname":"示例"}`, "示例"},
		{`{"uid":"B","nickname":"其他"}`, ""},
		{`{"code":1,"data":{"uid":"A","nickname":"示例"}}`, ""},
		{`{"nickname":"示例"}`, ""},
	} {
		e, _, _ := workerFixture(t)
		e.adapter = profileClient(t, "", tc.body)
		a := e.state.Accounts["A"]
		expires := time.Now().Add(time.Hour)
		a.Secret.ExpiresAt = &expires
		a.Secret.Nickname = "原名称"
		raw, _ := json.Marshal(e.snapshot())
		if strings.Contains(string(raw), "nickname") {
			t.Fatal("sent name before support was negotiated")
		}
		e.reportNames = true
		in := p.CatalogRequest{AccountRef: "A", Epoch: 1, OwnerEpoch: 1}
		f := e.updateProfile(t.Context(), in)
		if (f.code == "") != (tc.want != "") || a.State != "ready" || a.maintenance != maintenanceIdle {
			t.Fatal("bad sync state")
		}
		if tc.want == "" {
			tc.want = "原名称"
		}
		if a.Secret.Nickname != tc.want || e.state.Accounts["B"].Secret.Nickname != "" {
			t.Fatal("wrong account updated")
		}
		if e.updateProfile(t.Context(), in).status != 429 {
			t.Fatal("no cooldown")
		}
		raw, _ = json.Marshal(e.snapshot())
		if !strings.Contains(string(raw), tc.want) || strings.Contains(string(raw), "local-only") {
			t.Fatal("invalid snapshot")
		}
	}
}
