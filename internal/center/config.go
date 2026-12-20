package center

import (
	"errors"
	"fmt"
	"net/netip"
	"net/url"
	"os"
	"strconv"
	"strings"
)

var DefaultRepo string

type Config struct {
	LANOrigin, LANListen                           string
	LANClients                                     netip.Prefix
	APIListen, APIBaseURL                          string
	WGSocket, WGEndpoint, CDN                      string
	DataDir, WebDir, SSHDir                        string
	Origin, WebListen, InternalListen, InternalURL string
	CenterIP                                       netip.Addr
	Workers                                        []netip.Prefix
	WorkerPort                                     int
	ReleaseURL, ReleaseManifest                    string
	ManifestURL, RegistryPrefix                    string
}

func env(key, fallback string) string {
	if s := os.Getenv("MESH_" + key); s != "" {
		return s
	}
	return fallback
}
func DataDir() string { return env("DATA_DIR", "data") }

func FromEnv() (Config, error) {
	c := Config{WGSocket: env("WG_SOCKET", ""), WGEndpoint: env("WG_ENDPOINT", ""), CDN: strings.TrimRight(env("ASSET_CDN", ""), "/"), DataDir: DataDir(), WebDir: env("WEB_DIR", "web/dist"), SSHDir: env("SSH_DIR", "/run/mesh-ssh"),
		Origin: os.Getenv("MESH_PUBLIC_ORIGIN"), WebListen: env("WEB_LISTEN", "127.0.0.1:18780"), InternalListen: env("INTERNAL_LISTEN", "10.77.61.1:18781"),
		InternalURL: env("INTERNAL_URL", "https://10.77.61.1:18781"), ReleaseURL: strings.TrimSuffix(os.Getenv("MESH_RELEASE_URL"), "/"), ReleaseManifest: env("RELEASE_MANIFEST", "/app/release.json"),
		ManifestURL: strings.TrimSpace(os.Getenv("MESH_MANIFEST_URL")), RegistryPrefix: strings.TrimSuffix(strings.TrimSpace(os.Getenv("MESH_REGISTRY_PREFIX")), "/")}
	c.APIListen, c.APIBaseURL = env("API_LISTEN", ""), env("API_BASE_URL", "")
	if c.APIListen != "" && c.APIBaseURL == "" {
		return c, errors.New("独立 API 端口须配置 MESH_API_BASE_URL")
	}
	if c.APIBaseURL != "" {
		u, err := url.Parse(c.APIBaseURL)
		if err != nil || u.Hostname() == "" || c.APIBaseURL != u.Scheme+"://"+u.Host+"/v1" || (u.Scheme != "https" && u.Scheme != "http") {
			return c, errors.New("MESH_API_BASE_URL 必须为 http(s)://主机[:端口]/v1")
		}
	}
	if c.CDN != "" && (!validRemoteURL(c.CDN, false) || strings.Contains(c.CDN, "..")) {
		return c, errors.New("MESH_ASSET_CDN 必须是可信 HTTPS 基址")
	}
	if c.ManifestURL == "" {
		if repo := env("RELEASE_REPO", DefaultRepo); repo != "" {
			c.ManifestURL = "https://cnb.cool/" + repo + "/-/git/raw/main/latest.json"
			if !validRemoteURL(c.ManifestURL, false) {
				return c, errors.New("MESH_RELEASE_REPO 无效")
			}
		}
	}
	u, err := url.Parse(c.Origin)
	if err != nil || u.Hostname() == "" || c.Origin != u.Scheme+"://"+u.Host || (u.Scheme != "https" && !(u.Scheme == "http" && (u.Hostname() == "127.0.0.1" || u.Hostname() == "localhost" || u.Hostname() == "::1"))) {
		return c, errors.New("MESH_PUBLIC_ORIGIN 必须是完整 HTTPS 来源且不含路径，本地调试可用 http://127.0.0.1:18780")
	}
	c.LANOrigin = env("LAN_ORIGIN", "")
	if c.LANOrigin != "" {
		host, err := netip.ParseAddrPort(strings.TrimPrefix(c.LANOrigin, "http://"))
		if err != nil || !host.Addr().Is4() || !host.Addr().IsPrivate() || host.Port() == 0 || host.Port() == 80 || c.LANOrigin != "http://"+host.String() {
			return c, errors.New("MESH_LAN_ORIGIN 必须为 http://私网IPv4:非默认端口")
		}
		c.LANListen = env("LAN_LISTEN", ":8082")
		subnet := netip.PrefixFrom(host.Addr(), 24).Masked()
		clients, err := netip.ParsePrefix(env("LAN_CIDR", subnet.String()))
		if err != nil || !clients.Addr().Is4() || !privateSubnet(clients) || !clients.Contains(host.Addr()) {
			return c, errors.New("MESH_LAN_CIDR 必须是包含管理地址的私网 IPv4 网段")
		}
		c.LANClients = clients.Masked()
	}
	addr, err := netip.ParseAddrPort(strings.TrimPrefix(c.InternalURL, "https://"))
	if err != nil || !strings.HasPrefix(c.InternalURL, "https://") || !addr.Addr().Is4() || !addr.Addr().IsPrivate() || addr.Port() == 0 {
		return c, errors.New("MESH_INTERNAL_URL 必须为 https://私网IPv4:端口")
	}
	c.CenterIP = addr.Addr()
	for _, s := range strings.Split(env("WORKER_CIDRS", "10.77.61.2/32,10.77.61.4/32"), ",") {
		p, err := netip.ParsePrefix(strings.TrimSpace(s))
		if err != nil || !p.Addr().Is4() || !p.Addr().IsPrivate() || !p.Masked().Addr().IsPrivate() {
			return c, fmt.Errorf("无效节点网段 %q", s)
		}
		c.Workers = append(c.Workers, p.Masked())
	}
	c.WorkerPort, err = strconv.Atoi(env("WORKER_PORT", "18782"))
	if err != nil || c.WorkerPort < 1 || c.WorkerPort > 65535 {
		return c, errors.New("MESH_WORKER_PORT 无效")
	}
	return c, nil
}
func (c Config) allowed(host string) bool {
	ip, err := netip.ParseAddr(host)
	if err != nil || !ip.Is4() || !ip.IsPrivate() || ip == c.CenterIP {
		return false
	}
	for _, p := range c.Workers {
		if p.Contains(ip) {
			return true
		}
	}
	return false
}

func privateSubnet(p netip.Prefix) bool {
	for _, block := range []string{"10.0.0.0/8", "172.16.0.0/12", "192.168.0.0/16"} {
		network := netip.MustParsePrefix(block)
		if network.Contains(p.Addr()) && p.Bits() >= network.Bits() {
			return true
		}
	}
	return false
}
