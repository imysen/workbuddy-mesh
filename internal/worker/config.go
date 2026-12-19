// Package worker 提供只接受已固定证书的中控访问的节点健康与心跳服务。
package worker

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// Config 是由中控导出的非秘密部署参数。证书和私钥仅在节点本机生成。
type Config struct {
	NodeID                  string `json:"nodeId"`
	Listen                  string `json:"listen"`
	CenterURL               string `json:"centerUrl"`
	CenterCertificateSHA256 string `json:"centerCertificateSha256"`
	StateDir                string `json:"stateDir"`
}

// LoadConfig 严格限制目标为私网 IP，避免公网绑定、环境代理和重定向。
func LoadConfig(path string) (Config, error) {
	var cfg Config
	raw, err := os.ReadFile(path)
	if err != nil {
		return cfg, fmt.Errorf("读取节点配置: %w", err)
	}
	dec := json.NewDecoder(bytes.NewReader(bytes.TrimPrefix(raw, []byte{0xef, 0xbb, 0xbf})))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&cfg); err != nil {
		return cfg, fmt.Errorf("解析节点配置: %w", err)
	}
	if err := dec.Decode(new(any)); !errors.Is(err, io.EOF) {
		return cfg, errors.New("配置只能包含一个 JSON 对象")
	}
	if !regexp.MustCompile(`^[a-zA-Z0-9_-]{1,128}$`).MatchString(cfg.NodeID) {
		return cfg, errors.New("nodeId 无效")
	}
	listen, ok := privateAddress(cfg.Listen)
	if !ok {
		return cfg, errors.New("listen 必须为指定私网 IP:端口")
	}
	cfg.Listen = listen.String()
	center, err := url.Parse(cfg.CenterURL)
	if err != nil || center.Scheme != "https" || strings.TrimSuffix(cfg.CenterURL, "/") != "https://"+center.Host {
		return cfg, errors.New("centerUrl 必须为 https://私网IP:端口")
	}
	endpoint, ok := privateAddress(center.Host)
	if !ok {
		return cfg, errors.New("centerUrl 必须为 https://私网IP:端口")
	}
	cfg.CenterURL = "https://" + endpoint.String()
	cfg.CenterCertificateSHA256 = strings.ToLower(cfg.CenterCertificateSHA256)
	if !regexp.MustCompile(`^[0-9a-f]{64}$`).MatchString(cfg.CenterCertificateSHA256) {
		return cfg, errors.New("centerCertificateSha256 必须是 64 位十六进制")
	}
	if strings.ContainsAny(cfg.StateDir, "\r\n\x00") {
		return cfg, errors.New("stateDir 不能包含换行符或空字符")
	}
	cfg.StateDir = filepath.Clean(cfg.StateDir)
	if !filepath.IsAbs(cfg.StateDir) || filepath.Dir(cfg.StateDir) == cfg.StateDir {
		return cfg, errors.New("stateDir 必须为独立的绝对目录")
	}
	return cfg, nil
}

func privateAddress(address string) (netip.AddrPort, bool) {
	addr, err := netip.ParseAddrPort(address)
	return addr, err == nil && addr.Addr().IsPrivate() && addr.Addr().Zone() == "" && !addr.Addr().Is4In6() && addr.Port() > 0
}
