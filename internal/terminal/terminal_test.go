package terminal

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"golang.org/x/crypto/ssh"
)

func TestInteractiveSession(t *testing.T) {
	n := newNode(t)
	c, result := openWS(t, t.Context(), n.target, n.dial, idleTimeout)
	expectFrame(t, c, websocket.TextMessage, `{"type":"ready"}`)
	expectFrame(t, c, websocket.BinaryMessage, "banner")
	if err := c.WriteMessage(websocket.TextMessage, []byte(`{"type":"resize","cols":157,"rows":41}`)); err != nil {
		t.Fatal(err)
	}
	if got := await(t, n.resized); got != [2]uint32{157, 41} {
		t.Fatal("incorrect SSH window dimensions")
	}
	keyboard := []byte{0, 27, 91, 65, 255, 13}
	if err := c.WriteMessage(websocket.BinaryMessage, keyboard); err != nil {
		t.Fatal(err)
	}
	expectFrame(t, c, websocket.BinaryMessage, string(keyboard))
	close(n.finish)
	if _, _, err := c.ReadMessage(); !websocket.IsCloseError(err, websocket.CloseNormalClosure) {
		t.Fatalf("unexpected close: %v", err)
	}
	if err := await(t, result); err != nil {
		t.Fatal(err)
	}
	await(t, n.done)
	if n.opened.Load() != 1 {
		t.Fatal("expected one successful open")
	}
}

func TestWrongHostRejectedBeforeAuthentication(t *testing.T) {
	n := newNode(t)
	_, other := keyPair(t)
	n.target.HostKeySHA256 = ssh.FingerprintSHA256(other.PublicKey())
	c, result := openWS(t, t.Context(), n.target, n.dial, idleTimeout)
	expectFrame(t, c, websocket.TextMessage, `{"type":"error","message":"`+errHostKey.Error()+`"}`)
	if !errors.Is(await(t, result), errHostKey) {
		t.Fatal("missing fingerprint failure")
	}
	await(t, n.done)
	if n.opened.Load() != 0 || n.authorized.Load() != 0 {
		t.Fatal("attempted authentication against untrusted host")
	}
}

func TestRevokeAndIdle(t *testing.T) {
	for _, mode := range []string{"revoked", "idle", "invalid-input", "browser-closed"} {
		t.Run(mode, func(t *testing.T) {
			n := newNode(t)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			idle := idleTimeout
			if mode == "idle" {
				idle = 75 * time.Millisecond
			}
			c, result := openWS(t, ctx, n.target, n.dial, idle)
			expectFrame(t, c, websocket.TextMessage, `{"type":"ready"}`)
			expectFrame(t, c, websocket.BinaryMessage, "banner")
			var want error
			switch mode {
			case "revoked":
				cancel()
			case "idle":
				want = errIdle
			case "browser-closed":
				c.Close()
			case "invalid-input":
				want = errInput
				if err := c.WriteMessage(websocket.TextMessage, []byte(`{"type":"exec"}`)); err != nil {
					t.Fatal(err)
				}
			}
			if want != nil {
				expectFrame(t, c, websocket.TextMessage, `{"type":"error","message":"`+want.Error()+`"}`)
			}
			if err := await(t, result); !errors.Is(err, want) {
				t.Fatalf("unexpected result: %v", err)
			}
			await(t, n.done)
		})
	}
}

func TestDisconnectDuringHandshake(t *testing.T) {
	n := newNode(t)
	stalled := make(chan net.Conn, 1)
	dial := func(context.Context, string, string) (net.Conn, error) {
		a, b := net.Pipe()
		stalled <- b
		return a, nil
	}
	c, result := openWS(t, t.Context(), n.target, dial, idleTimeout)
	peer := await(t, stalled)
	defer peer.Close()
	c.Close()
	if err := await(t, result); err != nil {
		t.Fatal(err)
	}
	if n.opened.Load() != 0 {
		t.Fatal("unexpected successful open")
	}
}

func TestRejectBeforeUpgrade(t *testing.T) {
	target := newNode(t).target
	for _, tt := range []struct{ field, value string }{
		{"origin", ""}, {"origin", "null"}, {"origin", "https://mesh.test.example"}, {"origin", "https://mesh.test/"}, {"origin", "duplicate"},
		{"protocol", "ticket.fake"}, {"address", "127.0.0.1:22"}, {"address", "10.10.1.1:0"}, {"address", "192.0.2.1:22"},
		{"address", "host.invalid:22"}, {"address", "[fd00::1%eth0]:22"}, {"address", "[::ffff:10.1.1.1]:22"}, {"pin", ""}, {"pin", "SHA256:invalid"},
		{"user", "admin\n"}, {"path", "relative"},
	} {
		t.Run(tt.field+"-"+tt.value, func(t *testing.T) {
			req := httptest.NewRequest("GET", "/terminal", nil)
			req.Header.Set("Origin", testOrigin)
			req.Header.Set("Sec-WebSocket-Protocol", protocol)
			dst := target
			want := errTarget
			switch tt.field {
			case "origin":
				want = errDenied
				if tt.value == "duplicate" {
					req.Header.Add("Origin", testOrigin)
				} else {
					req.Header.Set("Origin", tt.value)
				}
			case "protocol":
				req.Header.Set("Sec-WebSocket-Protocol", tt.value)
				want = errDenied
			case "address":
				dst.Address = tt.value
			case "pin":
				dst.HostKeySHA256 = tt.value
			case "user":
				dst.User = tt.value
			case "path":
				dst.KeyPath = tt.value
			}
			w := httptest.NewRecorder()
			if err := Serve(t.Context(), w, req, dst, testOrigin); !errors.Is(err, want) || (w.Code != http.StatusForbidden && w.Code != http.StatusBadRequest) {
				t.Fatalf("unexpected handshake: %v, %d", err, w.Code)
			}
		})
	}
}

func TestStrictResize(t *testing.T) {
	for _, msg := range []string{
		`{"type":"resize","cols":1,"rows":2,"address":"ignored"}`,
		`{"type":"resize","cols":1,"rows":2,"rows":3}`,
		`{"type":"resize","cols":1,"Rows":2}`,
		`{"type":"resize","cols":0,"rows":2}`,
		`{"type":"resize","cols":-1,"rows":2}`,
		`{"type":"resize","cols":1024,"rows":2}`,
		`{"type":"resize","cols":1,"rows":2}{}`,
		`{"type":"resize","cols":1,"rows":2`,
		`{"type":"resize","cols":1.5,"rows":2}`,
		`{"type":"resize","cols":1}`,
		`{"cols":1,"rows":2}`,
	} {
		if _, _, ok := size([]byte(msg)); ok {
			t.Fatal("accepted invalid resize")
		}
	}
}
