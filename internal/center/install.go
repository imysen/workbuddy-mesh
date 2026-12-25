package center

import (
	"encoding/json"
	"encoding/pem"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strings"
)

type installInfo struct {
	Command        string `json:"command"`
	UpgradeCommand string `json:"upgradeCommand,omitempty"`
	Config         string `json:"config"`
	Ready          bool   `json:"releaseReady"`
	Version        string `json:"version,omitempty"`
	WorkerImage    string `json:"workerImage,omitempty"`
	Detail         string `json:"detail"`
}

var bucket = regexp.MustCompile(`^https://[A-Za-z0-9.-]+(:[0-9]{1,5})?(/[A-Za-z0-9._~+-]+)*$`)

type resolvedRelease struct {
	manifest    ReleaseManifest
	scriptURL   string
	baseURL     string
	workerImage string
	manifestURL string
	centerCert  string
	centerURL   string
}

func (s *server) resolveRelease(versionOverride string) (*resolvedRelease, string) {
	st := s.effectiveSettings()
	centerCert := ""
	if len(s.pair.Certificate) > 0 {
		cert := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: s.pair.Certificate[0]})
		centerCert = string(cert)
	}

	// 1. 优先使用中控已同步的唯一清单。显式版本只用于防止检查后目标发生变化。
	stored, err := s.loadStoredRelease()
	if err != nil {
		return nil, "读取中控发布清单失败，请检查数据库。"
	}
	if versionOverride != "" && (stored == nil || stored.key() != versionOverride) {
		return nil, "目标版本已变化，请重新检查更新。"
	}
	if stored != nil {
		if err := validateReleaseManifest(stored, s.allowLocalSync); err != nil {
			return nil, "已存清单无效，请重新同步"
		}
		if stored.compatible() != nil {
			return nil, "推荐 Worker 与当前中控不兼容，请检查更新"
		}
		scriptURL := stored.ScriptURL
		baseURL := st.ReleaseURL
		if scriptURL == "" && baseURL != "" {
			scriptURL = baseURL + "/install.sh"
		}
		if scriptURL == "" {
			return nil, "已同步版本 " + stored.Version + "，但清单未提供 install.sh 地址且未配置发布基址。"
		}
		if !validRemoteURL(scriptURL, s.allowLocalSync) {
			return nil, "发布脚本地址格式无效，请核对版本清单或发布基址。"
		}
		if baseURL != "" && !validRemoteURL(baseURL, s.allowLocalSync) {
			return nil, "发布基址格式无效，请核对系统设置。"
		}
		var workerImage string
		if stored.Docker != nil && stored.Docker.WorkerImage != "" {
			workerImage = rewriteImageRegistry(stored.Docker.WorkerImage, st.RegistryPrefix)
		}
		return &resolvedRelease{
			manifest: *stored, centerCert: centerCert, centerURL: st.InternalURL,
			scriptURL:   scriptURL,
			baseURL:     baseURL,
			workerImage: workerImage,
			manifestURL: st.ManifestURL,
		}, ""
	}
	if st.ManifestURL != "" {
		return nil, "请先前往「调度配置 → 系统更新」检查更新。"
	}

	// 2. 向后兼容旧版：环境变量 MESH_RELEASE_URL + 本地文件 MESH_RELEASE_MANIFEST
	base := st.ReleaseURL
	u, err := url.Parse(base)
	if err != nil || !bucket.MatchString(base) || u.Hostname() == "" {
		return nil, "请先在系统设置中配置版本清单地址（latest.json）或 MESH_RELEASE_URL。也可下载配置文件手动部署。"
	}
	var legacy struct{ Version, Script, AMD64, ARM64, ARMv7 string }
	raw, err := os.ReadFile(s.cfg.ReleaseManifest)
	if err != nil || json.Unmarshal(raw, &legacy) != nil || !tag.MatchString(legacy.Version) || !digest.MatchString(legacy.Script) || !digest.MatchString(legacy.AMD64) || !digest.MatchString(legacy.ARM64) || (legacy.ARMv7 != "" && !digest.MatchString(legacy.ARMv7)) {
		return nil, "中控本地发布清单缺失或格式无效，请同步远端 latest.json 或核对 MESH_RELEASE_MANIFEST。"
	}
	if workerIssue(legacy.Version, 1) != "" {
		return nil, "旧版 Worker 与当前中控不兼容"
	}
	return &resolvedRelease{
		centerCert: centerCert, centerURL: st.InternalURL, manifest: ReleaseManifest{
			Version:      legacy.Version,
			ScriptURL:    base + "/install.sh",
			ScriptSHA256: legacy.Script,
			Binary: &BinaryRelease{
				AMD64SHA256: legacy.AMD64,
				ARM64SHA256: legacy.ARM64,
				ARMv7SHA256: legacy.ARMv7,
			},
		},
		scriptURL:   base + "/install.sh",
		baseURL:     base,
		manifestURL: st.ManifestURL,
	}, ""
}

// Keep the input readable. Only convert it at the v1 installer's CLI boundary.
func installerValue(raw string) string {
	return `"$(printf '%s' '` + strings.ReplaceAll(raw, "'", `'\''`) + `' | base64 | tr -d '\n')"`
}

func buildShellArgs(rel *resolvedRelease, config string, upgrade bool, mode string) string {
	var args []string
	if rel.baseURL != "" {
		args = append(args, fmt.Sprintf("--base-url '%s'", rel.baseURL))
	}
	if rel.manifest.Binary != nil {
		b := rel.manifest.Binary
		if b.AMD64SHA256 != "" {
			args = append(args, fmt.Sprintf("--amd64-sha '%s'", b.AMD64SHA256))
		}
		if b.ARM64SHA256 != "" {
			args = append(args, fmt.Sprintf("--arm64-sha '%s'", b.ARM64SHA256))
		}
		if b.ARMv7SHA256 != "" {
			args = append(args, fmt.Sprintf("--armv7-sha '%s'", b.ARMv7SHA256))
		}
		if b.AMD64URL != "" {
			args = append(args, fmt.Sprintf("--amd64-url '%s'", b.AMD64URL))
		}
		if b.ARM64URL != "" {
			args = append(args, fmt.Sprintf("--arm64-url '%s'", b.ARM64URL))
		}
		if b.ARMv7URL != "" {
			args = append(args, fmt.Sprintf("--armv7-url '%s'", b.ARMv7URL))
		}
	}
	if rel.workerImage != "" {
		args = append(args, fmt.Sprintf("--image '%s'", rel.workerImage))
	}
	if rel.manifestURL != "" {
		args = append(args, fmt.Sprintf("--manifest-url '%s'", rel.manifestURL))
	}
	if mode == "systemd" || mode == "docker" {
		args = append(args, fmt.Sprintf("--mode '%s'", mode))
	} else if mode == "enroll" && !upgrade {
		args = append(args, `--mode "$mesh_mode"`)
	}
	if upgrade {
		args = append(args, "--upgrade")
	} else if config != "" {
		args = append(args, "--config-b64 "+installerValue(config))
	}
	if rel.centerCert != "" {
		args = append(args, "--center-cert "+installerValue(rel.centerCert), fmt.Sprintf("--center-url '%s'", rel.centerURL))
	}
	return strings.Join(args, " \\\n    ")
}

func buildVerifiedCommand(rel *resolvedRelease, config string, upgrade bool, mode string, nonInteractiveSudo bool) string {
	sudo := "sudo"
	if nonInteractiveSudo {
		sudo = "sudo -n"
	}
	fallback := "exit 1"
	if b := rel.manifest.Binary; b != nil && strings.HasPrefix(b.AMD64URL, "https://cnb.cool/") && strings.HasSuffix(b.AMD64URL, "/mesh-worker-linux-amd64.tar.gz") {
		fallback = fmt.Sprintf("download '%s/install.sh'", strings.TrimSuffix(b.AMD64URL, "/mesh-worker-linux-amd64.tar.gz"))
	}
	return fmt.Sprintf(`(
  set -eu
  d=$(mktemp -d)
  trap 'rm -f "$d/install.sh"; rmdir "$d"' EXIT
  download() {
    curl -fsSL --proto '=https' --proto-redir '=https' --max-redirs 3 \
      --connect-timeout 15 --max-time 90 "$1" -o "$d/install.sh" &&
    printf '%%s  %%s\n' '%s' "$d/install.sh" | sha256sum -c -
  }
  echo "正在下载并校验 Worker 安装脚本…" >&2
  download '%s' || %s
  if [ "$(id -u)" = 0 ]; then set -- sh; else set -- %s sh; fi
  "$@" "$d/install.sh" \
    %s
)`, rel.manifest.ScriptSHA256, rel.scriptURL, fallback, sudo, buildShellArgs(rel, config, upgrade, mode))
}

func (s *server) install(w http.ResponseWriter, r *http.Request) {
	n, err := s.getNode(r.PathValue("id"))
	if err != nil {
		dbError(w, err)
		return
	}
	if !s.allowed(n.IP) {
		fail(w, 409, "invalid_ip", "该地址不在当前允许的 WireGuard 范围内")
		return
	}
	st := s.effectiveSettings()
	config, _ := json.MarshalIndent(map[string]string{
		"nodeId":                  n.ID,
		"listen":                  fmt.Sprintf("%s:%d", n.IP, st.WorkerPort),
		"centerUrl":               st.InternalURL,
		"centerCertificateSha256": s.pin,
		"stateDir":                "/var/lib/mesh-worker",
	}, "", "  ")
	out := installInfo{Config: string(config)}
	rel, detail := s.resolveRelease("")
	if rel == nil {
		out.Detail = detail
		respond(w, 200, out)
		return
	}
	out.Ready = true
	out.Version = rel.manifest.Version
	out.WorkerImage = rel.workerImage
	out.Detail = "发布版本 " + rel.manifest.Version + " · 在目标节点的 Linux 终端运行，脚本和程序/镜像都会先核对 SHA-256。"
	out.Command = buildVerifiedCommand(rel, string(config), false, "", false)
	out.UpgradeCommand = buildVerifiedCommand(rel, "", true, "", false)
	respond(w, 200, out)
}
