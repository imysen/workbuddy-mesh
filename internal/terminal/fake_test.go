package terminal

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/pem"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"golang.org/x/crypto/ssh"
)

const testOrigin = "https://mesh.test"

// 仅在回环地址模拟 sshd；shell 请求只返回固定横幅、字节回显，不调用系统命令。
type fakeNode struct {
	target             Target
	config             ssh.ServerConfig
	authorized, opened atomic.Int32
	resized            chan [2]uint32
	done               chan struct{}
	finish             chan struct{}
}

func keyPair(t *testing.T) (ed25519.PrivateKey, ssh.Signer) {
	t.Helper()
	_, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := ssh.NewSignerFromKey(key)
	if err != nil {
		t.Fatal(err)
	}
	return key, signer
}

func newNode(t *testing.T) *fakeNode {
	t.Helper()
	_, host := keyPair(t)
	key, client := keyPair(t)
	block, err := ssh.MarshalPrivateKey(key, "")
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "node.test")
	if err := os.WriteFile(path, pem.EncodeToMemory(block), 0600); err != nil {
		t.Fatal(err)
	}
	n := &fakeNode{resized: make(chan [2]uint32, 1), done: make(chan struct{}), finish: make(chan struct{})}
	n.target = Target{Address: "10.33.11.42:2222", User: "mesh", HostKeySHA256: ssh.FingerprintSHA256(host.PublicKey()), KeyPath: path, OnReady: func() { n.opened.Add(1) }}
	n.config.AddHostKey(host)
	n.config.PublicKeyCallback = func(meta ssh.ConnMetadata, candidate ssh.PublicKey) (*ssh.Permissions, error) {
		n.authorized.Add(1)
		if meta.User() == "mesh" && bytes.Equal(client.PublicKey().Marshal(), candidate.Marshal()) {
			return nil, nil
		}
		return nil, errors.New("wrong test key")
	}
	return n
}

func (n *fakeNode) dial(ctx context.Context, network, addr string) (net.Conn, error) {
	if network != "tcp" || addr != n.target.Address {
		return nil, errors.New("unexpected destination")
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	defer ln.Close()
	client, err := new(net.Dialer).DialContext(ctx, network, ln.Addr().String())
	if err != nil {
		return nil, err
	}
	server, err := ln.Accept()
	if err != nil {
		client.Close()
		return nil, err
	}
	go n.run(server)
	return client, nil
}

func (n *fakeNode) run(raw net.Conn) {
	defer close(n.done)
	defer raw.Close()
	_ = raw.SetDeadline(time.Now().Add(10 * time.Second))
	conn, chans, requests, err := ssh.NewServerConn(raw, &n.config)
	if err != nil {
		return
	}
	defer conn.Close()
	go ssh.DiscardRequests(requests)
	next, ok := <-chans
	if !ok || next.ChannelType() != "session" {
		return
	}
	ch, reqs, err := next.Accept()
	if err != nil {
		return
	}
	defer ch.Close()
	pty := false
	for {
		select {
		case <-n.finish:
			_, _ = ch.SendRequest("exit-status", false, ssh.Marshal(struct{ Status uint32 }{0}))
			return
		case r, ok := <-reqs:
			if !ok {
				return
			}
			switch r.Type {
			case "pty-req":
				var p struct {
					Term                      string
					Cols, Rows, Width, Height uint32
					Modes                     string
				}
				pty = ssh.Unmarshal(r.Payload, &p) == nil && p.Term == "xterm-256color" && p.Cols > 0 && p.Rows > 0
				_ = r.Reply(pty, nil)
			case "shell":
				if !pty || len(r.Payload) > 0 {
					return
				}
				_ = r.Reply(true, nil)
				_, _ = ch.Write([]byte("banner"))
				go func() { _, _ = io.Copy(ch, ch) }()
			case "window-change":
				var w struct{ Cols, Rows, Width, Height uint32 }
				if ssh.Unmarshal(r.Payload, &w) != nil {
					return
				}
				n.resized <- [2]uint32{w.Cols, w.Rows}
			default:
				_ = r.Reply(false, nil)
			}
		}
	}
}

func openWS(t *testing.T, ctx context.Context, target Target, dial dialFunc, idle time.Duration) (*websocket.Conn, <-chan error) {
	t.Helper()
	result := make(chan error, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		result <- serve(ctx, w, r, target, testOrigin, dial, idle)
	}))
	t.Cleanup(srv.Close)
	d := websocket.Dialer{Subprotocols: []string{"ticket.fake-for-test", protocol}, HandshakeTimeout: 5 * time.Second}
	c, resp, err := d.Dial("ws"+strings.TrimPrefix(srv.URL, "http"), http.Header{"Origin": {testOrigin}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	if c.Subprotocol() != protocol || strings.Join(resp.Header.Values("Sec-WebSocket-Protocol"), ";") != protocol {
		t.Fatal("unexpected WebSocket subprotocol")
	}
	if err := c.SetReadDeadline(time.Now().Add(5 * time.Second)); err != nil {
		t.Fatal(err)
	}
	return c, result
}

func await[T any](t *testing.T, ch <-chan T) T {
	t.Helper()
	select {
	case got := <-ch:
		return got
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for terminal event")
		var zero T
		return zero
	}
}

func expectFrame(t *testing.T, c *websocket.Conn, kind int, want string) {
	t.Helper()
	got, data, err := c.ReadMessage()
	if kind == websocket.TextMessage {
		data = bytes.TrimSpace(data)
	}
	if err != nil || got != kind || string(data) != want {
		t.Fatalf("frame type = %d, len = %d, err = %v", got, len(data), err)
	}
}
