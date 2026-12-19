// Package terminal 将已授权的管理会话连接到预先登记的单个私网节点。
package terminal

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/gorilla/websocket"
	"golang.org/x/crypto/ssh"
)

const (
	protocol       = "mesh.ssh.v1"
	connectTimeout = 10 * time.Second
	writeTimeout   = 10 * time.Second
	idleTimeout    = 15 * time.Minute
	maxKeySize     = 64 << 10
)

var (
	username        = regexp.MustCompile(`^[a-zA-Z_][a-zA-Z0-9_.-]{0,63}$`)
	errDenied       = errors.New("终端请求无效")
	errTarget       = errors.New("节点 SSH 配置无效")
	errKey          = errors.New("中控 SSH 专用私钥不可用")
	errConnect      = errors.New("无法连接节点 SSH 服务")
	errHostKey      = errors.New("节点 SSH 主机指纹不匹配，已终止连接")
	errLogin        = errors.New("SSH 握手或密钥认证失败")
	errPTY          = errors.New("无法打开节点交互终端")
	errDisconnected = errors.New("终端连接已断开")
	errIdle         = errors.New("终端长时间无输入，已自动断开")
	errInput        = errors.New("终端消息格式无效")
)

// Target 必须来自中控已确认的节点记录及专用密钥挂载配置，不能取自 WebSocket 输入。
type Target struct {
	Address       string
	User          string
	HostKeySHA256 string
	KeyPath       string
	OnReady       func() // 可选，仅在 SSH 已成功打开交互终端时触发一次。
}

func (t Target) valid() bool {
	addr, err := netip.ParseAddrPort(t.Address)
	if err != nil || !addr.Addr().IsPrivate() || addr.Addr().Is4In6() || addr.Addr().Zone() != "" || addr.Port() == 0 {
		return false
	}
	pin, ok := strings.CutPrefix(t.HostKeySHA256, "SHA256:")
	if !ok || len(pin) != base64.RawStdEncoding.EncodedLen(sha256.Size) {
		return false
	}
	raw, err := base64.RawStdEncoding.Strict().DecodeString(pin)
	return err == nil && len(raw) == sha256.Size && username.MatchString(t.User) && filepath.IsAbs(t.KeyPath)
}

func (t Target) clientConfig() (*ssh.ClientConfig, error) {
	info, err := os.Lstat(t.KeyPath)
	if err != nil || !info.Mode().IsRegular() || info.Size() > maxKeySize {
		return nil, errKey
	}
	f, err := os.Open(t.KeyPath)
	if err != nil {
		return nil, errKey
	}
	defer f.Close()
	raw, err := io.ReadAll(io.LimitReader(f, maxKeySize+1))
	defer clear(raw)
	if err != nil || len(raw) > maxKeySize {
		return nil, errKey
	}
	signer, err := ssh.ParsePrivateKey(raw)
	if err != nil {
		return nil, errKey
	}
	return &ssh.ClientConfig{
		// 优先使用部署说明中核对的 Ed25519 主机指纹。其他算法也必须匹配固定指纹。
		HostKeyAlgorithms: append([]string{ssh.KeyAlgoED25519}, slices.DeleteFunc(ssh.SupportedAlgorithms().HostKeys, func(k string) bool { return k == ssh.KeyAlgoED25519 })...),
		User:              t.User,
		Auth:              []ssh.AuthMethod{ssh.PublicKeys(signer)},
		HostKeyCallback: func(_ string, _ net.Addr, key ssh.PublicKey) error {
			if ssh.FingerprintSHA256(key) != t.HostKeySHA256 {
				return errHostKey
			}
			return nil
		},
	}, nil
}

func validOrigin(r *http.Request, origin string) bool {
	values := r.Header.Values("Origin")
	u, err := url.Parse(origin)
	return len(values) == 1 && values[0] == origin && err == nil && u.Hostname() != "" &&
		(u.Scheme == "https" || u.Scheme == "http") && u.Scheme+"://"+u.Host == origin
}

type dialFunc func(context.Context, string, string) (net.Conn, error)

// Serve 在调用方校验管理员、二次确认、一次性票据与节点权限后接管 HTTP 响应。
// ctx 应随会话失效或 SSH 权限撤销而取消。错误仅描述阶段，不包含票据、地址或终端内容。
func Serve(ctx context.Context, w http.ResponseWriter, r *http.Request, target Target, origin string) error {
	dialer := net.Dialer{Timeout: connectTimeout, KeepAlive: 30 * time.Second}
	return serve(ctx, w, r, target, origin, dialer.DialContext, idleTimeout)
}

func serve(ctx context.Context, w http.ResponseWriter, r *http.Request, target Target, origin string, dial dialFunc, idle time.Duration) error {
	if ctx.Err() != nil || !validOrigin(r, origin) || !slices.Contains(websocket.Subprotocols(r), protocol) {
		http.Error(w, errDenied.Error(), http.StatusForbidden)
		return errDenied
	}
	if !target.valid() {
		http.Error(w, errTarget.Error(), http.StatusBadRequest)
		return errTarget
	}
	// 仅协商固定协议。浏览器另附的 ticket.* 仅供上层消费，不得回显。
	up := websocket.Upgrader{
		Subprotocols: []string{protocol}, HandshakeTimeout: connectTimeout,
		CheckOrigin: func(r *http.Request) bool { return validOrigin(r, origin) },
	}
	ws, err := up.Upgrade(w, r, nil)
	if err != nil {
		return errDenied
	}
	defer ws.Close()
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	stopRequest := context.AfterFunc(r.Context(), cancel)
	defer stopRequest()
	stopSocket := context.AfterFunc(ctx, func() { _ = ws.Close() })
	defer stopSocket()
	bridge := &bridge{ws: ws, cancel: cancel}
	input := make(chan frame, 8)
	go bridge.read(ctx, input)
	err = bridge.run(ctx, target, dial, input, idle)
	if ctx.Err() != nil {
		return nil // 主动关闭浏览器或中控取消会话，连接已销毁。
	}
	code := websocket.CloseNormalClosure
	if err != nil {
		code = websocket.CloseInternalServerErr
		if errors.Is(err, errInput) || errors.Is(err, errIdle) {
			code = websocket.ClosePolicyViolation
		}
		_ = bridge.status("error", err.Error())
	}
	_ = ws.WriteControl(websocket.CloseMessage, websocket.FormatCloseMessage(code, ""), time.Now().Add(writeTimeout))
	return err
}
