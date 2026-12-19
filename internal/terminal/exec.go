package terminal

import (
	"bytes"
	"context"
	"errors"
	"net"
	"sync"
	"time"

	"golang.org/x/crypto/ssh"
)

const maxExecOutput = 128 << 10

type limitedBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
	max int
}

func (l *limitedBuffer) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	remain := l.max - l.buf.Len()
	if remain > 0 {
		if len(p) > remain {
			_, _ = l.buf.Write(p[:remain])
		} else {
			_, _ = l.buf.Write(p)
		}
	}
	return len(p), nil
}

func (l *limitedBuffer) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.buf.String()
}

// Exec runs a single non-interactive command over SSH against a pre-registered private node
// using the exact same host-key SHA-256 pinning and private-key checks as interactive terminals.
func Exec(ctx context.Context, target Target, command string) (string, error) {
	dialer := net.Dialer{Timeout: connectTimeout, KeepAlive: 30 * time.Second}
	return execWithDial(ctx, target, command, dialer.DialContext)
}

func execWithDial(ctx context.Context, target Target, command string, dial dialFunc) (string, error) {
	if ctx.Err() != nil {
		return "", ctx.Err()
	}
	if !target.valid() {
		return "", errTarget
	}
	if command == "" {
		return "", errors.New("远程命令不能为空")
	}
	cfg, err := target.clientConfig()
	if err != nil {
		return "", err
	}
	conn, err := dial(ctx, "tcp", target.Address)
	if err != nil {
		return "", errConnect
	}
	defer conn.Close()

	stopDial := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer stopDial()

	c, chans, reqs, err := ssh.NewClientConn(conn, target.Address, cfg)
	if err != nil {
		if errors.Is(err, errHostKey) {
			return "", errHostKey
		}
		return "", errLogin
	}
	client := ssh.NewClient(c, chans, reqs)
	defer client.Close()

	sess, err := client.NewSession()
	if err != nil {
		return "", errLogin
	}
	defer sess.Close()

	out := &limitedBuffer{max: maxExecOutput}
	sess.Stdout = out
	sess.Stderr = out

	stopSess := context.AfterFunc(ctx, func() {
		_ = sess.Close()
		_ = client.Close()
	})
	defer stopSess()

	runErr := sess.Run(command)
	if ctx.Err() != nil {
		return out.String(), ctx.Err()
	}
	return out.String(), runErr
}
