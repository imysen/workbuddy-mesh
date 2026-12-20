package center

import (
	"context"
	"net"
	"net/http"

	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/gorilla/websocket"
	"workbuddymesh/internal/terminal"
)

func (s *server) target(w http.ResponseWriter, id string) (node, bool) {
	n, err := s.getNode(id)
	if err != nil {
		dbError(w, err)
		return n, false
	}
	if !s.allowed(n.IP) || !n.SSH.Enabled || !n.SSH.KeyAvailable {
		fail(w, 409, "ssh_disabled", "请核对节点地址、SSH 开关及中控专用密钥")
		return n, false
	}
	return n, true
}
func (s *server) issue(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Password string `json:"password"`
	}
	if !decode(w, r, &req) {
		return
	}
	id, ss := r.PathValue("id"), current(r)
	if !nodeID.MatchString(id) {
		fail(w, 400, "invalid_node", "节点 ID 无效")
		return
	}
	if !s.verify(w, req.Password, "ssh.ticket", id, ss) {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.validLocked(ss) {
		expired(w)
		return
	}
	if _, ok := s.target(w, id); !ok {
		return
	}
	if len(s.tickets) >= 32 {
		fail(w, 429, "tickets", "终端连接过多，请稍后再试")
		return
	}
	if err := record(s.db, "ssh.ticket", id, "success"); err != nil {
		dbError(w, err)
		return
	}
	key := token()
	s.tickets[key] = ticket{ss.id, id, time.Now().Add(30 * time.Second)}
	respond(w, 200, map[string]string{"ticket": key})
}
func (s *server) consume(w http.ResponseWriter, ss session, id, key string) (node, context.Context, func(), bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	t, ok := s.tickets[key]
	if !ok || t.sid != ss.id || t.node != id || !t.expires.After(time.Now()) || !s.validLocked(ss) {
		fail(w, 403, "ticket", "终端授权无效或已过期")
		return node{}, nil, nil, false
	}
	delete(s.tickets, key)
	n, ok := s.target(w, id)
	if !ok {
		return node{}, nil, nil, false
	}
	count := 0
	for _, a := range s.terminals {
		if a.node == id {
			count++
		}
	}
	if count >= 2 || len(s.terminals) >= 8 {
		fail(w, 429, "busy", "终端数量已达上限")
		return node{}, nil, nil, false
	}
	ctx, cancel := context.WithDeadline(context.Background(), ss.expires)
	s.terminalWG.Add(1)
	s.terminals[key] = active{ss.id, id, cancel}
	return n, ctx, func() { cancel(); s.mu.Lock(); delete(s.terminals, key); s.mu.Unlock(); s.terminalWG.Done() }, true
}
func (s *server) connect(w http.ResponseWriter, r *http.Request) {
	origin := s.consoleOrigin(current(r).lan)
	protocols := websocket.Subprotocols(r)
	if r.Method != "GET" || !websocket.IsWebSocketUpgrade(r) || r.URL.RawQuery != "" || r.Header.Get("Origin") != origin || len(protocols) != 2 || !slices.Contains(protocols, "mesh.ssh.v1") {
		fail(w, 403, "protocol", "无效的终端请求")
		return
	}
	var key string
	for _, p := range protocols {
		if strings.HasPrefix(p, "ticket.") {
			key = strings.TrimPrefix(p, "ticket.")
		}
	}
	id := r.PathValue("id")
	n, ctx, done, ok := s.consume(w, current(r), id, key)
	if !ok {
		return
	}
	defer done()
	var connected atomic.Bool
	target := terminal.Target{Address: net.JoinHostPort(n.IP, strconv.Itoa(n.SSH.Port)), User: n.SSH.User, HostKeySHA256: n.SSH.HostKey, KeyPath: s.nodeKey(n), OnReady: func() { connected.Store(true); s.audit("ssh.open", id, "success") }}
	r.Header.Set("Sec-WebSocket-Protocol", "mesh.ssh.v1")
	err := terminal.Serve(ctx, w, r, target, origin)
	if !connected.Load() {
		s.audit("ssh.open", id, "failure")
		return
	}
	result := "success"
	if err != nil {
		result = "failure"
	}
	s.audit("ssh.close", id, result)
}
