package terminal

import (
	"context"
	"encoding/binary"
	"errors"
	"net"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"
)

func TestExecWithPinnedHostKey(t *testing.T) {
	n := newNode(t)
	var received string

	dialExec := func(ctx context.Context, network, addr string) (net.Conn, error) {
		if network != "tcp" || addr != n.target.Address {
			return nil, errors.New("unexpected addr")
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
		srv, err := ln.Accept()
		if err != nil {
			client.Close()
			return nil, err
		}
		go func() {
			defer srv.Close()
			_ = srv.SetDeadline(time.Now().Add(5 * time.Second))
			conn, chans, reqs, err := ssh.NewServerConn(srv, &n.config)
			if err != nil {
				return
			}
			defer conn.Close()
			go ssh.DiscardRequests(reqs)
			chReq, ok := <-chans
			if !ok {
				return
			}
			ch, chReqs, err := chReq.Accept()
			if err != nil {
				return
			}
			defer ch.Close()
			for r := range chReqs {
				if r.Type == "exec" && len(r.Payload) >= 4 {
					length := binary.BigEndian.Uint32(r.Payload[:4])
					if int(4+length) <= len(r.Payload) {
						received = string(r.Payload[4 : 4+length])
					}
					_ = r.Reply(true, nil)
					_, _ = ch.Write([]byte("upgraded-ok\n"))
					_, _ = ch.SendRequest("exit-status", false, ssh.Marshal(struct{ Status uint32 }{0}))
					return
				}
				_ = r.Reply(false, nil)
			}
		}()
		return client, nil
	}

	out, err := execWithDial(context.Background(), n.target, "echo ok", dialExec)
	if err != nil {
		t.Fatalf("execWithDial failed: %v", err)
	}
	if received != "echo ok" || !strings.Contains(out, "upgraded-ok") {
		t.Fatalf("unexpected exec result: cmd=%q out=%q", received, out)
	}

	// Wrong host key fingerprint must be rejected before running command.
	bad := n.target
	bad.HostKeySHA256 = "SHA256:" + strings.Repeat("A", 43)
	if _, err := execWithDial(context.Background(), bad, "echo nope", dialExec); !errors.Is(err, errHostKey) {
		t.Fatalf("expected errHostKey, got %v", err)
	}
}
