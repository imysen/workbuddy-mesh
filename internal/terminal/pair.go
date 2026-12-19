package terminal

import (
	"context"
	"golang.org/x/crypto/ssh"
	"io"
	"net"
	"strings"
	"time"
)

// Pair reads only the public worker fingerprint; all later operations use pinned Target.
func Pair(ctx context.Context, address, path string) (string, string, error) {
	t := Target{User: "root", KeyPath: path, Address: address}
	cfg, err := t.clientConfig()
	if err != nil {
		return "", "", err
	}
	var host string
	cfg.HostKeyCallback = func(_ string, _ net.Addr, k ssh.PublicKey) error { host = ssh.FingerprintSHA256(k); return nil }
	d := net.Dialer{Timeout: 5 * time.Second}
	conn, err := d.DialContext(ctx, "tcp", address)
	if err != nil {
		return "", "", err
	}
	defer conn.Close()
	conn.SetDeadline(time.Now().Add(9 * time.Second))
	cc, ch, rq, err := ssh.NewClientConn(conn, address, cfg)
	if err != nil {
		return "", "", err
	}
	c := ssh.NewClient(cc, ch, rq)
	defer c.Close()
	sess, err := c.NewSession()
	if err != nil {
		return "", "", err
	}
	defer sess.Close()
	out, err := sess.StdoutPipe()
	if err != nil {
		return "", "", err
	}
	if err = sess.Start("head -c 65 /var/lib/mesh-worker/certificate.sha256"); err != nil {
		return "", "", err
	}
	raw, err := io.ReadAll(io.LimitReader(out, 66))
	if err != nil {
		return "", "", err
	}
	return strings.TrimSpace(string(raw)), host, sess.Wait()
}
