package center

import (
	"database/sql"
	"errors"
	"log"
	"net/http"
	"net/url"
	"strconv"
	"strings"
)

// Only the public asset prefix belongs here. Upload credentials stay in CI.
type assetSettings struct {
	Version      int64  `json:"version"`
	Mode         string `json:"mode"`
	BaseURL      string `json:"baseUrl"`
	EffectiveURL string `json:"effectiveUrl"`
}

func (s *server) resolveAssets(a *assetSettings) error {
	a.BaseURL = strings.TrimRight(strings.TrimSpace(a.BaseURL), "/")
	switch a.Mode {
	case "inherit":
		a.BaseURL, a.EffectiveURL = "", s.cfg.CDN
	case "local":
		a.BaseURL, a.EffectiveURL = "", ""
	case "custom":
		if !validRemoteURL(a.BaseURL, false) || strings.Contains(a.BaseURL, "..") || strings.HasSuffix(a.BaseURL, "/assets") {
			return invalid("请填写可信的 HTTPS 加速基址，不带 /assets、参数或凭据")
		}
		u, _ := url.Parse(a.BaseURL)
		if port := u.Port(); port != "" {
			if n, err := strconv.Atoi(port); err != nil || n < 1 || n > 65535 {
				return invalid("CDN 端口无效")
			}
		}
		a.EffectiveURL = a.BaseURL
	default:
		return invalid("请选择前端资源加载方式")
	}
	return nil
}

func (s *server) loadAssetSettings() {
	a := assetSettings{Mode: "inherit"}
	err := s.db.QueryRow(`SELECT version,mode,base_url FROM asset_settings WHERE id=1`).Scan(&a.Version, &a.Mode, &a.BaseURL)
	if (err != nil && !errors.Is(err, sql.ErrNoRows)) || s.resolveAssets(&a) != nil {
		log.Print("无法读取前端 CDN 配置，已使用本地资源")
		a = assetSettings{Version: a.Version, Mode: "local"}
	}
	s.assets = a
}

func (s *server) assetSettings() assetSettings {
	s.cfgMu.RLock()
	defer s.cfgMu.RUnlock()
	return s.assets
}

func (s *server) putAssetSettings(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Version  int64  `json:"version"`
		Mode     string `json:"mode"`
		BaseURL  string `json:"baseUrl"`
		Password string `json:"password"`
	}
	if !decode(w, r, &req) {
		return
	}
	next := assetSettings{Version: req.Version + 1, Mode: req.Mode, BaseURL: req.BaseURL}
	if err := s.resolveAssets(&next); err != nil {
		report(w, err)
		return
	}
	const action = "settings.cdn"
	if !s.verify(w, req.Password, action, "", current(r)) {
		return
	}
	if !s.manage(w, r, action, "", func(tx *sql.Tx) error {
		var result sql.Result
		var err error
		if req.Version == 0 {
			result, err = tx.Exec(`INSERT OR IGNORE INTO asset_settings(id,version,mode,base_url) VALUES(1,1,?,?)`, next.Mode, next.BaseURL)
		} else {
			result, err = tx.Exec(`UPDATE asset_settings SET version=version+1,mode=?,base_url=? WHERE id=1 AND version=?`, next.Mode, next.BaseURL, req.Version)
		}
		if err != nil {
			return err
		}
		if n, _ := result.RowsAffected(); n != 1 {
			return conflict("CDN 设置已被修改，请重新读取后再保存")
		}
		return nil
	}) {
		return
	}
	s.cfgMu.Lock()
	if next.Version > s.assets.Version {
		s.assets = next
	}
	s.cfgMu.Unlock()
	respond(w, 200, next)
}
