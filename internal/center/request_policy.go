package center

import (
	"database/sql"
	"encoding/json"
	"net/http"
	"strings"
	p "workbuddymesh/internal/protocol"
)

// These controls apply at ingress. Workers only receive standard protocol messages.
type requestPolicy struct {
	Version         int64    `json:"version"`
	Mode            string   `json:"mode"`
	Prompt          string   `json:"prompt"`
	ReplaceIdentity bool     `json:"replaceIdentity"`
	Identity        string   `json:"identity"`
	History         int      `json:"historyTurns"`
	StripNames      bool     `json:"stripNames"`
	Blocked         []string `json:"blockedModels"`
}

func domesticID(name string) string {
	return strings.TrimSpace(strings.TrimPrefix(strings.ToLower(strings.TrimSpace(name)), "cn:"))
}

func (v *requestPolicy) validate() error {
	if v.Version < 1 || (v.Mode != "passthrough" && v.Mode != "append" && v.Mode != "replace") || v.History < 0 || v.History > 1000 {
		return invalid("请检查提示词模式和历史轮数（0–1000）")
	}
	if len(v.Prompt) > 16384 || strings.ContainsRune(v.Prompt, 0) || (v.Mode != "passthrough" && strings.TrimSpace(v.Prompt) == "") {
		return invalid("追加或替换模式需填写系统提示词，最长 16 KiB")
	}
	if v.Mode == "replace" {
		v.ReplaceIdentity = false
	}
	v.Identity = strings.TrimSpace(v.Identity)
	if len(v.Identity) > 1024 || strings.ContainsAny(v.Identity, "\r\n\x00") || v.ReplaceIdentity && v.Identity == "" {
		return invalid("请填写单行身份首句，最长 1024 字节")
	}
	if v.Blocked == nil || len(v.Blocked) > 256 {
		return invalid("模型黑名单最多 256 项")
	}
	ids := []string{}
	seen := map[string]bool{}
	for _, raw := range v.Blocked {
		id := domesticID(raw)
		if !p.ValidModel(id) || strings.ContainsAny(id, "*,，") || strings.HasPrefix(id, "global:") || strings.HasPrefix(id, "cn:") {
			return invalid("请填写国内版模型 ID，支持裸名和 cn: 前缀，不支持通配符")
		}
		if !seen[id] {
			ids = append(ids, id)
			seen[id] = true
		}
	}
	v.Blocked = ids
	return nil
}

func readRequestPolicy(db queryer) (requestPolicy, error) {
	var v requestPolicy
	var raw string
	err := db.QueryRow(`SELECT data FROM request_policy WHERE id=1`).Scan(&raw)
	if err != nil {
		return v, err
	}
	if err = json.Unmarshal([]byte(raw), &v); err != nil {
		return v, err
	}
	err = v.validate()
	return v, err
}

func (v requestPolicy) denies(model string) bool {
	if len(v.Blocked) == 0 {
		return false
	}
	name := domesticID(model)
	for _, id := range v.Blocked {
		if id == name {
			return true
		}
	}
	return false
}
func (v requestPolicy) visible(models []string) []string {
	if len(v.Blocked) == 0 {
		return models
	}
	// Catalog slices may still be shared with the upstream cache.
	out := make([]string, 0, len(models))
	for _, m := range models {
		if !v.denies(m) {
			out = append(out, m)
		}
	}
	return out
}
func (s *server) getRequestPolicy(w http.ResponseWriter, r *http.Request) {
	v, err := readRequestPolicy(s.db)
	if err != nil {
		report(w, err)
		return
	}
	respond(w, 200, v)
}
func (s *server) putRequestPolicy(w http.ResponseWriter, r *http.Request) {
	var next requestPolicy
	if !decodeLimited(w, r, &next, 128<<10) {
		return
	}
	if err := next.validate(); err != nil {
		report(w, err)
		return
	}
	if s.manage(w, r, "requests.update", "", func(tx *sql.Tx) error {
		current, err := readRequestPolicy(tx)
		if err != nil {
			return err
		}
		if next.Version != current.Version {
			return conflict("请求配置已被修改，请重新读取后再保存")
		}
		next.Version++
		_, err = tx.Exec(`UPDATE request_policy SET data=? WHERE id=1`, jsonText(next))
		return err
	}) {
		respond(w, 200, next)
	}
}
