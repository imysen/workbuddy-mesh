package terminal

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"sync"
	"time"

	"github.com/gorilla/websocket"
	"golang.org/x/crypto/ssh"
)

const (
	pingEvery  = 25 * time.Second
	pongLimit  = 3 * pingEvery
	maxMessage = 64 << 10
)

type frame struct {
	kind int
	data []byte
}

// SSH 的 stdout / stderr 是两个并发写入者，浏览器只允许一个数据写入者。
type bridge struct {
	ws     *websocket.Conn
	cancel context.CancelFunc
	mu     sync.Mutex
	ready  bool
}

func (b *bridge) Write(data []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if !b.ready {
		return 0, errDisconnected
	}
	if b.ws.SetWriteDeadline(time.Now().Add(writeTimeout)) != nil || b.ws.WriteMessage(websocket.BinaryMessage, data) != nil {
		b.cancel()
		return 0, errDisconnected
	}
	return len(data), nil
}

func (b *bridge) status(kind, message string) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.ready = false
	return b.statusLocked(kind, message)
}

func (b *bridge) statusLocked(kind, message string) error {
	event := struct {
		Type    string `json:"type"`
		Message string `json:"message,omitempty"`
	}{kind, message}
	if b.ws.SetWriteDeadline(time.Now().Add(writeTimeout)) != nil || b.ws.WriteJSON(event) != nil {
		return errDisconnected
	}
	return nil
}

// 在 SSH 握手前就开始监听，以便浏览器中途关闭时立即中断拨号和握手。
func (b *bridge) read(ctx context.Context, input chan<- frame) {
	defer b.cancel()
	b.ws.SetReadLimit(maxMessage)
	refresh := func(string) error { return b.ws.SetReadDeadline(time.Now().Add(pongLimit)) }
	b.ws.SetPongHandler(refresh)
	if refresh("") != nil {
		return
	}
	for {
		kind, data, err := b.ws.ReadMessage()
		if err != nil {
			return
		}
		select {
		case input <- frame{kind, data}:
		case <-ctx.Done():
			return
		}
	}
}

func (b *bridge) run(ctx context.Context, t Target, dial dialFunc, input <-chan frame, idle time.Duration) error {
	cfg, err := t.clientConfig()
	if err != nil {
		return err
	}
	raw, err := dial(ctx, "tcp", t.Address)
	if err != nil {
		return errConnect
	}
	// 关闭底层连接同时解锁握手、PTY、窗口等待、读写以及 Wait，不等待远端回复。
	defer raw.Close()
	stop := context.AfterFunc(ctx, func() { _ = raw.Close() })
	defer stop()
	if raw.SetDeadline(time.Now().Add(connectTimeout)) != nil {
		return errConnect
	}
	conn, chans, reqs, err := ssh.NewClientConn(raw, t.Address, cfg)
	if errors.Is(err, errHostKey) {
		return errHostKey
	}
	if err != nil {
		return errLogin
	}
	client := ssh.NewClient(conn, chans, reqs)
	session, err := client.NewSession()
	if err != nil {
		return errPTY
	}
	stdin, err := session.StdinPipe()
	if err != nil || session.RequestPty("xterm-256color", 24, 80, ssh.TerminalModes{}) != nil {
		return errPTY
	}
	if err := b.start(session); err != nil {
		return err
	}
	if raw.SetDeadline(time.Time{}) != nil {
		return errDisconnected
	}
	if t.OnReady != nil {
		t.OnReady()
	}
	return b.forward(ctx, session, stdin, input, idle)
}

func (b *bridge) start(session *ssh.Session) error {
	// 首帧始终是 ready，即使节点登录横幅在 Shell 返回前已经到达。
	b.mu.Lock()
	defer b.mu.Unlock()
	session.Stdout, session.Stderr = b, b
	if session.Shell() != nil {
		return errPTY
	}
	if err := b.statusLocked("ready", ""); err != nil {
		return err
	}
	b.ready = true
	return nil
}

func (b *bridge) forward(ctx context.Context, session *ssh.Session, stdin io.Writer, input <-chan frame, idle time.Duration) error {
	end := make(chan error, 1)
	go func() { end <- session.Wait() }()
	timer := time.NewTimer(idle)
	defer timer.Stop()
	ping := time.NewTicker(pingEvery)
	defer ping.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case err := <-end:
			var exited *ssh.ExitError
			if err != nil && !errors.As(err, &exited) {
				return errDisconnected
			}
			return nil
		case <-timer.C:
			return errIdle
		case <-ping.C:
			if b.ws.WriteControl(websocket.PingMessage, nil, time.Now().Add(writeTimeout)) != nil {
				return errDisconnected
			}
		case f := <-input:
			if ctx.Err() != nil {
				return nil
			}
			// SSH 的流量窗口耗尽时，单设 TCP 写截止时间不能解锁 stdin.Write。
			stop := time.AfterFunc(writeTimeout, b.cancel)
			err := f.apply(session, stdin)
			stop.Stop()
			if err != nil {
				return err
			}
			if f.kind == websocket.BinaryMessage && len(f.data) != 0 {
				timer.Reset(idle)
			}
		}
	}
}

func (f frame) apply(session *ssh.Session, stdin io.Writer) error {
	switch f.kind {
	case websocket.BinaryMessage:
		if len(f.data) == 0 {
			return nil
		}
		if n, err := stdin.Write(f.data); err != nil || n != len(f.data) {
			return errDisconnected
		}
	case websocket.TextMessage:
		cols, rows, ok := size(f.data)
		if !ok {
			return errInput
		}
		if session.WindowChange(rows, cols) != nil {
			return errDisconnected
		}
	default:
		return errInput
	}
	return nil
}

// 文本只允许唯一的 resize 对象，字段区分大小写、不可重复、不可携带其他参数。
func size(data []byte) (int, int, bool) {
	if len(data) > 256 {
		return 0, 0, false
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	if tok, err := dec.Token(); err != nil || tok != json.Delim('{') {
		return 0, 0, false
	}
	var kind string
	var cols, rows int
	for dec.More() {
		key, err := dec.Token()
		if err != nil {
			return 0, 0, false
		}
		switch key {
		case "type":
			if kind != "" || dec.Decode(&kind) != nil || kind != "resize" {
				return 0, 0, false
			}
		case "cols":
			if cols != 0 || dec.Decode(&cols) != nil || cols < 1 || cols > 1000 {
				return 0, 0, false
			}
		case "rows":
			if rows != 0 || dec.Decode(&rows) != nil || rows < 1 || rows > 1000 {
				return 0, 0, false
			}
		default:
			return 0, 0, false
		}
	}
	tok, err := dec.Token()
	return cols, rows, kind != "" && cols > 0 && rows > 0 && err == nil && tok == json.Delim('}') && errors.Is(dec.Decode(new(any)), io.EOF)
}
