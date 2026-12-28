package worker

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"runtime"
	"runtime/debug"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"workbuddymesh/internal/protocol"
)

const workerProtocol = 1

const heartbeatInterval = 15 * time.Second

type health struct {
	NodeID        string `json:"nodeId"`
	Version       string `json:"version"`
	Arch          string `json:"arch"`
	UptimeSeconds int64  `json:"uptimeSeconds"`
}

type service struct {
	cfg     Config
	version string
	start   time.Time
	client  *http.Client
	engine  *engine
	egress  atomic.Pointer[protocol.Egress]
}

var workerArch = func() string {
	if runtime.GOARCH == "arm" {
		if info, ok := debug.ReadBuildInfo(); ok {
			for _, setting := range info.Settings {
				if setting.Key == "GOARM" && strings.Split(setting.Value, ",")[0] == "7" {
					return "armv7"
				}
			}
		}
	}
	return runtime.GOARCH
}()

func (s *service) status() health {
	return health{NodeID: s.cfg.NodeID, Version: s.version, Arch: workerArch, UptimeSeconds: int64(time.Since(s.start) / time.Second)}
}

func (s *service) handler() http.Handler {
	mux := http.NewServeMux()
	if s.engine != nil {
		s.engine.routes(mux)
	}
	mux.HandleFunc("GET /internal/v1/health", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		if err := json.NewEncoder(w).Encode(s.status()); err != nil {
			log.Printf("响应健康检查: %v", err)
		}
	})
	return mux
}

func (s *service) heartbeat(ctx context.Context) error {
	data, err := json.Marshal(s.status())
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, s.cfg.CenterURL+"/internal/v1/heartbeats", bytes.NewReader(data))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	// Protocol 1 receivers reject unknown JSON fields; keep the heartbeat body stable.
	req.Header.Set("X-Mesh-Protocol", strconv.Itoa(workerProtocol))
	req.Header.Set("X-Mesh-Large-Requests", "1")
	req.Header.Set("X-Mesh-Machine", machineHeader(s.egress.Load()))
	resp, err := s.client.Do(req)
	if err != nil {
		return err
	}
	if err := resp.Body.Close(); err != nil {
		return err
	}
	if resp.StatusCode != http.StatusNoContent {
		return fmt.Errorf("中控返回 HTTP %d", resp.StatusCode)
	}
	return nil
}

func (s *service) sendHeartbeats(ctx context.Context) {
	delay := heartbeatInterval
	for {
		err := s.heartbeat(ctx)
		if ctx.Err() != nil {
			return
		}
		if err != nil {
			log.Printf("心跳未确认，请核对节点登记、证书和隧道：%v；%s 后重试", err, delay)
		}
		if err == nil {
			delay = heartbeatInterval
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(delay):
		}
		if err != nil {
			delay = min(delay*2, time.Minute)
		}
	}
}

func newService(cfg Config, version string, pair tls.Certificate) *service {
	return &service{cfg: cfg, version: version, start: time.Now(), client: &http.Client{
		Transport:     &http.Transport{TLSClientConfig: pinnedTLS(pair, cfg.CenterCertificateSHA256, x509.ExtKeyUsageServerAuth), DisableKeepAlives: true},
		Timeout:       8 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}}
}

// systemd 的 NOTIFY_SOCKET 同时支持文件路径和以 @ 开头的 Linux 抽象套接字。
func notifyReady() error {
	address := os.Getenv("NOTIFY_SOCKET")
	if address == "" {
		return nil // 手动前台运行
	}
	conn, err := net.DialTimeout("unixgram", address, 2*time.Second)
	if err != nil {
		return err
	}
	defer conn.Close()
	if err := conn.SetWriteDeadline(time.Now().Add(2 * time.Second)); err != nil {
		return err
	}
	_, err = conn.Write([]byte("READY=1"))
	return err
}

// Run 绑定固定私网地址后再发心跳，等待确认时持续接受已固定的中控健康检查。
func Run(ctx context.Context, cfg Config, version string) error {
	if _, ok := privateAddress(cfg.Listen); !ok {
		return errors.New("节点监听地址必须为私网地址")
	}
	// 首次启动必须先确认本机持有此地址，避免错误配置留下绑定其他机器的持久化身份。
	listener, err := net.Listen("tcp", cfg.Listen)
	if err != nil {
		return fmt.Errorf("监听 WireGuard 地址: %w", err)
	}
	defer listener.Close()
	pair, err := nodeIdentity(cfg)
	if err != nil {
		return fmt.Errorf("加载节点身份: %w", err)
	}
	service := newService(cfg, version, pair)
	service.engine, err = newEngine(service, pair)
	if err != nil {
		return fmt.Errorf("打开节点本地状态: %w", err)
	}
	defer service.engine.close()
	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	server := &http.Server{
		Handler: service.handler(), TLSConfig: pinnedTLS(pair, cfg.CenterCertificateSHA256, x509.ExtKeyUsageClientAuth),
		ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 15 * time.Second, IdleTimeout: 10 * time.Second,
		BaseContext:    func(net.Listener) context.Context { return runCtx },
		MaxHeaderBytes: 16 << 10,
	}
	// 就绪只依赖本机监听和身份；首次安装需等返回指纹后才能由中控确认心跳。
	if os.Getenv("MESH_CONTAINER") == "1" {
		closeProbe, err := serveReadiness(readySocket)
		if err != nil {
			return fmt.Errorf("启动容器就绪探针: %w", err)
		}
		defer closeProbe()
	}
	if err := notifyReady(); err != nil {
		return fmt.Errorf("发送 systemd 就绪通知: %w", err)
	}
	serveDone := make(chan error, 1)
	go func() { serveDone <- server.ServeTLS(listener, "", "") }()
	controlDone := make(chan struct{})
	go func() { defer close(controlDone); service.engine.serve(runCtx) }()
	heartbeatDone := make(chan struct{})
	go service.monitorEgress(runCtx)
	go func() { defer close(heartbeatDone); service.sendHeartbeats(runCtx) }()
	log.Printf("节点控制层就绪 listen=%s version=%s", cfg.Listen, version)
	select {
	case <-ctx.Done():
		stopCtx, stop := context.WithTimeout(context.Background(), 5*time.Second)
		defer stop()
		err = server.Shutdown(stopCtx)
		if serveErr := <-serveDone; !errors.Is(serveErr, http.ErrServerClosed) {
			err = errors.Join(err, serveErr)
		}
	case err = <-serveDone:
		cancel()
	}
	<-heartbeatDone
	<-controlDone
	return err
}
