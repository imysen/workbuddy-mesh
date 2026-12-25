package center

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/netip"
	"net/url"
	"regexp"
	"strings"
	"time"
)

var (
	releaseVersionRe = regexp.MustCompile(`^v[0-9][a-zA-Z0-9.+_-]{0,60}$`)
	httpsURLRe       = regexp.MustCompile(`^https://[A-Za-z0-9.-]+(:[0-9]{1,5})?(/[A-Za-z0-9._~+-]+)*$`)
	localTestURLRe   = regexp.MustCompile(`^http://127\.0\.0\.1(:[0-9]{1,5})?(/[A-Za-z0-9._~+-]+)*$`)
	registryPrefixRe = regexp.MustCompile(`^[a-z0-9.-]+(:[0-9]{1,5})?(/[a-z0-9._-]+)+$`)
	ociDigestImageRe = regexp.MustCompile(`^[a-z0-9.-]+(:[0-9]{1,5})?(/[a-z0-9._-]+)+(:[a-zA-Z0-9._-]+)?@sha256:[0-9a-f]{64}$`)
)

// RuntimeSettings holds network and release coordinates configurable from the Center UI.
type RuntimeSettings struct {
	Version        int64    `json:"version"`
	InternalURL    string   `json:"internalUrl"`
	WorkerCIDRs    []string `json:"workerCidrs"`
	WorkerPort     int      `json:"workerPort"`
	ManifestURL    string   `json:"manifestUrl"`
	ReleaseURL     string   `json:"releaseUrl"`
	RegistryPrefix string   `json:"registryPrefix"`
}

type runtimeOverride struct {
	settings RuntimeSettings
	centerIP netip.Addr
	workers  []netip.Prefix
}

// DockerRelease describes immutable digest-pinned container images for a release.
type DockerRelease struct {
	WorkerImage string `json:"workerImage,omitempty"`
	CenterImage string `json:"centerImage,omitempty"`
}

// BinaryRelease describes SHA-256 verified Linux Worker archives.
type BinaryRelease struct {
	AMD64URL    string `json:"amd64Url,omitempty"`
	AMD64SHA256 string `json:"amd64Sha256,omitempty"`
	ARM64URL    string `json:"arm64Url,omitempty"`
	ARM64SHA256 string `json:"arm64Sha256,omitempty"`
	ARMv7URL    string `json:"armv7Url,omitempty"`
	ARMv7SHA256 string `json:"armv7Sha256,omitempty"`
}

// ReleaseManifest is the platform-agnostic latest.json / release manifest schema.
type ReleaseManifest struct {
	// version remains the Worker version for legacy installers; release identifies the pair.
	SchemaVersion        int            `json:"schemaVersion,omitempty"`
	Release              string         `json:"release,omitempty"`
	WorkerRelease        string         `json:"workerRelease,omitempty"`
	CenterVersion        string         `json:"centerVersion,omitempty"`
	WorkerVersion        string         `json:"workerVersion,omitempty"`
	WorkerProtocol       int            `json:"workerProtocol,omitempty"`
	MinimumWorkerVersion string         `json:"minimumWorkerVersion,omitempty"`
	SupportedProtocols   []int          `json:"supportedProtocols,omitempty"`
	Version              string         `json:"version"`
	PublishedAt          string         `json:"publishedAt,omitempty"`
	ScriptURL            string         `json:"scriptUrl,omitempty"`
	ScriptSHA256         string         `json:"scriptSha256"`
	Docker               *DockerRelease `json:"docker,omitempty"`
	Binary               *BinaryRelease `json:"binary,omitempty"`
}

type releaseSummary struct {
	CenterVersion  string    `json:"centerVersion"`
	WorkerVersion  string    `json:"workerVersion"`
	WorkerProtocol int       `json:"workerProtocol"`
	Compatible     bool      `json:"compatible"`
	Version        string    `json:"version"`
	PublishedAt    string    `json:"publishedAt,omitempty"`
	Active         bool      `json:"active"`
	SyncedAt       time.Time `json:"syncedAt"`
	HasDocker      bool      `json:"hasDocker"`
	HasBinary      bool      `json:"hasBinary"`
}

func (s *server) loadRuntimeSettings() {
	var st RuntimeSettings
	var cidrsRaw string
	err := s.db.QueryRow(`SELECT version,internal_url,worker_cidrs,worker_port,manifest_url,release_url,registry_prefix FROM runtime_settings WHERE id=1`).
		Scan(&st.Version, &st.InternalURL, &cidrsRaw, &st.WorkerPort, &st.ManifestURL, &st.ReleaseURL, &st.RegistryPrefix)
	if err != nil {
		return
	}
	if json.Unmarshal([]byte(cidrsRaw), &st.WorkerCIDRs) != nil {
		return
	}
	ov, err := buildRuntimeOverride(st)
	if err != nil {
		return
	}
	s.cfgMu.Lock()
	s.override = ov
	s.cfgMu.Unlock()
}

func buildRuntimeOverride(st RuntimeSettings) (*runtimeOverride, error) {
	st.InternalURL = strings.TrimSpace(st.InternalURL)
	st.ManifestURL = strings.TrimSpace(st.ManifestURL)
	st.ReleaseURL = strings.TrimSuffix(strings.TrimSpace(st.ReleaseURL), "/")
	st.RegistryPrefix = strings.TrimSuffix(strings.TrimSpace(st.RegistryPrefix), "/")

	addr, err := netip.ParseAddrPort(strings.TrimPrefix(st.InternalURL, "https://"))
	if err != nil || !strings.HasPrefix(st.InternalURL, "https://") || !addr.Addr().Is4() || !addr.Addr().IsPrivate() || addr.Port() == 0 {
		return nil, invalid("中控回连地址必须为 https://私网IPv4:端口")
	}
	if st.WorkerPort < 1 || st.WorkerPort > 65535 {
		return nil, invalid("Worker 监听端口无效")
	}
	if len(st.WorkerCIDRs) == 0 || len(st.WorkerCIDRs) > 64 {
		return nil, invalid("请至少配置一个有效的私网 WireGuard 网段（最多 64 条）")
	}
	var prefixes []netip.Prefix
	cleanCIDRs := make([]string, 0, len(st.WorkerCIDRs))
	seen := map[string]bool{}
	for _, raw := range st.WorkerCIDRs {
		raw = strings.TrimSpace(raw)
		p, err := netip.ParsePrefix(raw)
		if err != nil || !p.Addr().Is4() || !p.Addr().IsPrivate() || !p.Masked().Addr().IsPrivate() {
			return nil, invalid(fmt.Sprintf("无效节点网段 %q，仅允许私网 IPv4 CIDR", raw))
		}
		masked := p.Masked()
		text := masked.String()
		if !seen[text] {
			seen[text] = true
			prefixes = append(prefixes, masked)
			cleanCIDRs = append(cleanCIDRs, text)
		}
	}
	st.WorkerCIDRs = cleanCIDRs
	if st.ManifestURL != "" && !validRemoteURL(st.ManifestURL, false) {
		return nil, invalid("版本清单地址必须为不含特殊字符的 HTTPS 链接")
	}
	if st.ReleaseURL != "" && !validRemoteURL(st.ReleaseURL, false) {
		return nil, invalid("脚本/归档发布基址必须为不含特殊字符的 HTTPS 链接")
	}
	if st.RegistryPrefix != "" && !registryPrefixRe.MatchString(st.RegistryPrefix) {
		return nil, invalid("镜像仓库前缀格式无效（示例：docker.cnb.cool/组织/仓库）")
	}
	return &runtimeOverride{settings: st, centerIP: addr.Addr(), workers: prefixes}, nil
}

func validRemoteURL(raw string, allowLocal bool) bool {
	if raw == "" || len(raw) > 512 {
		return false
	}
	u, err := url.Parse(raw)
	if err != nil || u.Hostname() == "" || u.RawQuery != "" || u.Fragment != "" || u.User != nil {
		return false
	}
	if httpsURLRe.MatchString(raw) {
		return true
	}
	return allowLocal && localTestURLRe.MatchString(raw)
}

func (s *server) effectiveSettings() RuntimeSettings {
	s.cfgMu.RLock()
	ov := s.override
	s.cfgMu.RUnlock()
	if ov != nil {
		st := ov.settings
		st.WorkerCIDRs = append([]string(nil), st.WorkerCIDRs...)
		return st
	}
	cidrs := make([]string, 0, len(s.cfg.Workers))
	for _, p := range s.cfg.Workers {
		cidrs = append(cidrs, p.String())
	}
	return RuntimeSettings{
		Version:        0,
		InternalURL:    s.cfg.InternalURL,
		WorkerCIDRs:    cidrs,
		WorkerPort:     s.cfg.WorkerPort,
		ManifestURL:    s.cfg.ManifestURL,
		ReleaseURL:     s.cfg.ReleaseURL,
		RegistryPrefix: s.cfg.RegistryPrefix,
	}
}

func (s *server) allowed(host string) bool {
	s.cfgMu.RLock()
	ov := s.override
	s.cfgMu.RUnlock()
	if ov == nil {
		return s.cfg.allowed(host)
	}
	ip, err := netip.ParseAddr(host)
	if err != nil || !ip.Is4() || !ip.IsPrivate() || ip == ov.centerIP {
		return false
	}
	for _, p := range ov.workers {
		if p.Contains(ip) {
			return true
		}
	}
	return false
}

func (s *server) workerPort() int {
	s.cfgMu.RLock()
	ov := s.override
	s.cfgMu.RUnlock()
	if ov != nil {
		return ov.settings.WorkerPort
	}
	return s.cfg.WorkerPort
}

func validateReleaseManifest(m *ReleaseManifest, allowLocal bool) error {
	m.Version = strings.TrimSpace(m.Version)
	m.PublishedAt = strings.TrimSpace(m.PublishedAt)
	m.ScriptURL = strings.TrimSpace(m.ScriptURL)
	m.ScriptSHA256 = strings.ToLower(strings.TrimSpace(m.ScriptSHA256))
	if !m.validPair() {
		return invalid("发布组合、组件版本或支持的通信协议无效")
	}
	if !releaseVersionRe.MatchString(m.Version) {
		return invalid("清单版本号格式无效（须以 v 开头，如 v0.3.0）")
	}
	if !digest.MatchString(m.ScriptSHA256) {
		return invalid("清单缺少有效的 install.sh SHA-256 摘要")
	}
	if m.ScriptURL != "" && !validRemoteURL(m.ScriptURL, allowLocal) {
		return invalid("清单 scriptUrl 必须为安全的 HTTPS 链接")
	}
	hasDocker := false
	if m.Docker != nil {
		m.Docker.WorkerImage = strings.TrimSpace(m.Docker.WorkerImage)
		m.Docker.CenterImage = strings.TrimSpace(m.Docker.CenterImage)
		if m.Docker.WorkerImage != "" {
			if !ociDigestImageRe.MatchString(m.Docker.WorkerImage) {
				return invalid("清单 docker.workerImage 必须包含 @sha256:<64位摘要>")
			}
			hasDocker = true
		}
		if m.Docker.CenterImage != "" && !ociDigestImageRe.MatchString(m.Docker.CenterImage) {
			return invalid("清单 docker.centerImage 必须包含 @sha256:<64位摘要>")
		}
	}
	hasBinary := false
	if m.Binary != nil {
		m.Binary.AMD64URL = strings.TrimSpace(m.Binary.AMD64URL)
		m.Binary.ARM64URL = strings.TrimSpace(m.Binary.ARM64URL)
		m.Binary.AMD64SHA256 = strings.ToLower(strings.TrimSpace(m.Binary.AMD64SHA256))
		m.Binary.ARM64SHA256 = strings.ToLower(strings.TrimSpace(m.Binary.ARM64SHA256))
		m.Binary.ARMv7URL = strings.TrimSpace(m.Binary.ARMv7URL)
		m.Binary.ARMv7SHA256 = strings.ToLower(strings.TrimSpace(m.Binary.ARMv7SHA256))
		if *m.Binary != (BinaryRelease{}) {
			if m.Binary.ARMv7URL != "" || m.Binary.ARMv7SHA256 != "" {
				if !digest.MatchString(m.Binary.ARMv7SHA256) || (m.Binary.ARMv7URL == "" && (m.Binary.AMD64URL != "" || m.Binary.ARM64URL != "")) || (m.Binary.ARMv7URL != "" && !validRemoteURL(m.Binary.ARMv7URL, allowLocal)) {
					return invalid("清单 armv7 下载地址或 SHA-256 无效")
				}
			}
			if !digest.MatchString(m.Binary.AMD64SHA256) || !digest.MatchString(m.Binary.ARM64SHA256) {
				return invalid("清单 binary 必须同时包含有效的 amd64 和 arm64 SHA-256")
			}
			if m.Binary.AMD64URL != "" && !validRemoteURL(m.Binary.AMD64URL, allowLocal) {
				return invalid("清单 binary.amd64Url 无效")
			}
			if m.Binary.ARM64URL != "" && !validRemoteURL(m.Binary.ARM64URL, allowLocal) {
				return invalid("清单 binary.arm64Url 无效")
			}
			hasBinary = true
		}
	}
	if !hasDocker && !hasBinary {
		return invalid("清单至少需要包含 Docker 镜像或 Linux 二进制归档信息")
	}
	return nil
}

func rewriteImageRegistry(imageRef, prefix string) string {
	if imageRef == "" || prefix == "" {
		return imageRef
	}
	idx := strings.LastIndex(imageRef, "/")
	if idx < 0 || idx+1 >= len(imageRef) {
		return imageRef
	}
	rewritten := strings.TrimSuffix(prefix, "/") + "/" + imageRef[idx+1:]
	if !ociDigestImageRe.MatchString(rewritten) {
		return imageRef
	}
	return rewritten
}

func (s *server) loadStoredRelease(version string) (*ReleaseManifest, error) {
	var raw string
	var err error
	if version != "" {
		err = s.db.QueryRow(`SELECT manifest_json FROM releases WHERE version=?`, version).Scan(&raw)
	} else {
		err = s.db.QueryRow(`SELECT manifest_json FROM releases WHERE active=1 ORDER BY synced_at DESC LIMIT 1`).Scan(&raw)
	}
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var m ReleaseManifest
	if err := json.Unmarshal([]byte(raw), &m); err != nil {
		return nil, err
	}
	return &m, nil
}

func (s *server) listReleases() ([]releaseSummary, error) {
	rows, err := s.db.Query(`SELECT version,published_at,active,manifest_json,synced_at FROM releases ORDER BY synced_at DESC, version DESC LIMIT 50`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []releaseSummary{}
	for rows.Next() {
		var item releaseSummary
		var raw string
		var ts int64
		if err := rows.Scan(&item.Version, &item.PublishedAt, &item.Active, &raw, &ts); err != nil {
			return nil, err
		}
		item.SyncedAt = time.Unix(ts, 0).UTC()
		var m ReleaseManifest
		if json.Unmarshal([]byte(raw), &m) == nil {
			item.CenterVersion = m.CenterVersion
			if m.SchemaVersion < 2 {
				item.CenterVersion = m.Version
			}
			item.WorkerVersion = m.Version
			item.WorkerProtocol = m.protocol()
			item.Compatible = m.compatible() == nil
			item.HasDocker = m.Docker != nil && m.Docker.WorkerImage != ""
			item.HasBinary = m.Binary != nil && m.Binary.AMD64SHA256 != "" && m.Binary.ARM64SHA256 != ""
		}
		out = append(out, item)
	}
	return out, rows.Err()
}

func (s *server) getSettings(w http.ResponseWriter, r *http.Request) {
	active, err := s.loadStoredRelease("")
	if err != nil {
		report(w, err)
		return
	}
	history, err := s.listReleases()
	if err != nil {
		report(w, err)
		return
	}
	respond(w, 200, map[string]any{
		"settings":             s.effectiveSettings(),
		"assets":               s.assetSettings(),
		"minimumWorkerVersion": minimumWorkerVersion, "supportedProtocols": supportedProtocols,
		"activeRelease": active, "centerVersion": Version, "autoEnroll": s.cfg.WGSocket != "",
		"releases": history,
	})
}

func (s *server) putSettings(w http.ResponseWriter, r *http.Request) {
	var req RuntimeSettings
	if !decode(w, r, &req) {
		return
	}
	if req.Version < 0 {
		report(w, invalid("配置版本号无效"))
		return
	}
	ov, err := buildRuntimeOverride(req)
	if err != nil {
		report(w, err)
		return
	}
	if s.cfg.WGSocket != "" && (req.InternalURL != s.effectiveSettings().InternalURL || jsonText(req.WorkerCIDRs) != jsonText(s.effectiveSettings().WorkerCIDRs)) {
		if _, err := s.enrollmentPool(ov.settings); err != nil {
			report(w, err)
			return
		}
	}
	nextVer := req.Version + 1
	ov.settings.Version = nextVer
	cidrsJSON := jsonText(ov.settings.WorkerCIDRs)

	if s.manage(w, r, "settings.update", "", func(tx *sql.Tx) error {
		rows, err := tx.Query(`SELECT ip FROM managed_peers`)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var host string
			if err := rows.Scan(&host); err != nil {
				return err
			}
			addr, err := netip.ParseAddr(host)
			if err != nil {
				return err
			}
			allowed := false
			for _, prefix := range ov.workers {
				if prefix.Contains(addr) {
					allowed = true
					break
				}
			}
			if !allowed || addr == ov.centerIP {
				return conflict("新配置会排除已接入节点 " + host + "，请先迁移或废弃该节点")
			}
		}
		if err := rows.Err(); err != nil {
			return err
		}
		if req.Version == 0 {
			res, err := tx.Exec(`INSERT OR IGNORE INTO runtime_settings(id,version,internal_url,worker_cidrs,worker_port,manifest_url,release_url,registry_prefix) VALUES(1,1,?,?,?,?,?,?)`,
				ov.settings.InternalURL, cidrsJSON, ov.settings.WorkerPort, ov.settings.ManifestURL, ov.settings.ReleaseURL, ov.settings.RegistryPrefix)
			if err != nil {
				return err
			}
			if n, _ := res.RowsAffected(); n != 1 {
				return conflict("系统设置已被其他会话修改，请刷新后重试")
			}
			return nil
		}
		res, err := tx.Exec(`UPDATE runtime_settings SET version=version+1,internal_url=?,worker_cidrs=?,worker_port=?,manifest_url=?,release_url=?,registry_prefix=? WHERE id=1 AND version=?`,
			ov.settings.InternalURL, cidrsJSON, ov.settings.WorkerPort, ov.settings.ManifestURL, ov.settings.ReleaseURL, ov.settings.RegistryPrefix, req.Version)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n != 1 {
			return conflict("系统设置已被其他会话修改，请刷新后重试")
		}
		return nil
	}) {
		s.cfgMu.Lock()
		s.override = ov
		s.cfgMu.Unlock()
		respond(w, 200, ov.settings)
	}
}

func (s *server) fetchManifest(ctx context.Context, rawURL string) (ReleaseManifest, error) {
	if !validRemoteURL(rawURL, s.allowLocalSync) {
		return ReleaseManifest{}, invalid("版本清单地址必须为安全的 HTTPS 链接")
	}
	client := s.httpClient
	if client == nil {
		client = &http.Client{
			Timeout: 15 * time.Second,
			CheckRedirect: func(req *http.Request, via []*http.Request) error {
				if len(via) >= 3 {
					return errors.New("too many redirects")
				}
				if req.URL.Scheme != "https" && !(s.allowLocalSync && req.URL.Scheme == "http" && req.URL.Hostname() == "127.0.0.1") {
					return errors.New("non-https redirect blocked")
				}
				return nil
			},
		}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return ReleaseManifest{}, invalid("版本清单地址无效")
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Cache-Control", "no-cache")
	resp, err := client.Do(req)
	if err != nil {
		return ReleaseManifest{}, &problem{502, "manifest_fetch", "拉取远端版本清单失败，请检查网络或地址"}
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return ReleaseManifest{}, &problem{502, "manifest_status", fmt.Sprintf("远端版本清单返回状态码 %d", resp.StatusCode)}
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 64<<10+1))
	if err != nil || len(body) > 64<<10 {
		return ReleaseManifest{}, &problem{502, "manifest_size", "远端版本清单体积超限或读取失败"}
	}
	var m ReleaseManifest
	if err := json.Unmarshal(body, &m); err != nil {
		return ReleaseManifest{}, invalid("远端版本清单字段格式错误")
	}
	if m.ScriptSHA256 == "" {
		// 同样兼容扁平字段被部分解码的情况
		var legacy struct {
			Script string `json:"script"`
			AMD64  string `json:"amd64"`
			ARM64  string `json:"arm64"`
			ARMv7  string `json:"armv7"`
		}
		if json.Unmarshal(body, &legacy) == nil && legacy.Script != "" {
			m.ScriptSHA256 = legacy.Script
			if m.Binary == nil && (legacy.AMD64 != "" || legacy.ARM64 != "" || legacy.ARMv7 != "") {
				m.Binary = &BinaryRelease{AMD64SHA256: legacy.AMD64, ARM64SHA256: legacy.ARM64, ARMv7SHA256: legacy.ARMv7}
			}
		}
	}
	if err := validateReleaseManifest(&m, s.allowLocalSync); err != nil {
		return ReleaseManifest{}, err
	}
	return m, nil
}

func (s *server) syncRelease(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ManifestURL string `json:"manifestUrl"`
		Preview     bool   `json:"preview"`
	}
	if r.ContentLength != 0 && !decode(w, r, &req) {
		return
	}
	targetURL := strings.TrimSpace(req.ManifestURL)
	if targetURL == "" {
		targetURL = s.effectiveSettings().ManifestURL
	}
	if targetURL == "" {
		report(w, invalid("请先在系统设置中配置版本清单地址（latest.json）"))
		return
	}
	if !s.allowLocalSync && !regexp.MustCompile(`^https://cnb\.cool/[a-zA-Z0-9._-]+(?:/[a-zA-Z0-9._-]+)+/-/git/raw/main/latest\.json$`).MatchString(targetURL) {
		report(w, invalid("仅允许 CNB 公开仓 main 分支 latest.json"))
		return
	}
	manifest, err := s.fetchManifest(r.Context(), targetURL)
	if err != nil {
		report(w, err)
		return
	}
	if !s.allowLocalSync {
		origin := manifest.Version
		if manifest.SchemaVersion == 2 {
			origin = manifest.WorkerRelease
			repo := strings.TrimPrefix(strings.TrimSuffix(targetURL, "/-/git/raw/main/latest.json"), "https://cnb.cool/")
			registry := "docker.cnb.cool/" + repo + "/"
			d := manifest.Docker
			if d == nil || !strings.HasPrefix(d.WorkerImage, registry+"worker:"+manifest.Version+"@sha256:") || !strings.HasPrefix(d.CenterImage, registry+"center:"+manifest.CenterVersion+"@sha256:") {
				report(w, invalid("两端镜像必须匹配 CNB 仓库及对应组件版本"))
				return
			}
		}
		base := strings.TrimSuffix(targetURL, "/-/git/raw/main/latest.json") + "/-/releases/download/" + origin + "/"
		if b := manifest.Binary; b != nil && (b.AMD64URL != base+"mesh-worker-linux-amd64.tar.gz" || b.ARM64URL != base+"mesh-worker-linux-arm64.tar.gz" || (b.ARMv7SHA256 != "" && b.ARMv7URL != base+"mesh-worker-linux-armv7.tar.gz")) {
			report(w, invalid("二进制必须来自同一 CNB Release"))
			return
		}
		if d := manifest.Docker; d != nil && d.WorkerImage != "" && !strings.HasPrefix(d.WorkerImage, "docker.cnb.cool/") {
			report(w, invalid("Worker 镜像必须来自 CNB"))
			return
		}
	}
	if req.Preview {
		respond(w, 200, map[string]any{"manifest": manifest, "applied": false})
		return
	}
	if err := manifest.compatible(); err != nil {
		report(w, err)
		return
	}
	raw := jsonText(manifest)
	now := time.Now().Unix()
	if s.manage(w, r, "release.sync", "", func(tx *sql.Tx) error {
		if manifest.SchemaVersion == 2 {
			var previous string
			err := tx.QueryRow(`SELECT manifest_json FROM releases WHERE version=?`, manifest.key()).Scan(&previous)
			if err == nil && previous != raw {
				return conflict("已存在同名组合且清单不同，请使用新的发布版本")
			}
			if err != nil && !errors.Is(err, sql.ErrNoRows) {
				return err
			}
		}
		if _, err := tx.Exec(`UPDATE releases SET active=0`); err != nil {
			return err
		}
		_, err := tx.Exec(`INSERT INTO releases(version,active,published_at,manifest_json,synced_at) VALUES(?,1,?,?,?) ON CONFLICT(version) DO UPDATE SET active=1,published_at=excluded.published_at,manifest_json=excluded.manifest_json,synced_at=excluded.synced_at`,
			manifest.key(), manifest.PublishedAt, raw, now)
		return err
	}) {
		respond(w, 200, map[string]any{"manifest": manifest, "applied": true})
	}
}

func (s *server) activateRelease(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Version string `json:"version"`
	}
	if !decode(w, r, &req) {
		return
	}
	req.Version = strings.TrimSpace(req.Version)
	if !releaseID.MatchString(req.Version) {
		report(w, invalid("版本号格式无效"))
		return
	}
	var selected ReleaseManifest
	var raw string
	if s.manage(w, r, "release.activate", "", func(tx *sql.Tx) error {
		if err := tx.QueryRow(`SELECT manifest_json FROM releases WHERE version=?`, req.Version).Scan(&raw); err != nil {
			return err
		}
		if err := json.Unmarshal([]byte(raw), &selected); err != nil || selected.key() != req.Version {
			return invalid("历史版本清单无效")
		}
		if err := validateReleaseManifest(&selected, s.allowLocalSync); err != nil {
			return err
		}
		if err := selected.compatible(); err != nil {
			return err
		}
		if _, err := tx.Exec(`UPDATE releases SET active=0`); err != nil {
			return err
		}
		_, err := tx.Exec(`UPDATE releases SET active=1 WHERE version=?`, req.Version)
		return err
	}) {
		respond(w, 200, selected)
	}
}
