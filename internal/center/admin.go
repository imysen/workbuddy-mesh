package center

import (
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"unicode/utf8"
)

type policy struct {
	Advanced    *options `json:"advanced"`
	Version     int64    `json:"version"`
	Strategy    string   `json:"strategy"`
	Sticky      int      `json:"stickySeconds"`
	SnapshotTTL int      `json:"snapshotTtlSeconds"`
	QuotaTTL    int      `json:"quotaTtlSeconds"`
}
type queryer interface {
	QueryRow(string, ...any) *sql.Row
	Query(string, ...any) (*sql.Rows, error)
}

func readPolicy(db queryer) (policy, error) {
	p := policy{Advanced: defaultOptions()}
	var raw string
	err := db.QueryRow(`SELECT version,strategy,sticky,snapshot_ttl,quota_ttl,(SELECT data FROM policy_options WHERE id=1) FROM policy WHERE id=1`).Scan(&p.Version, &p.Strategy, &p.Sticky, &p.SnapshotTTL, &p.QuotaTTL, &raw)
	if err == nil {
		err = json.Unmarshal([]byte(raw), p.Advanced)
		p.Advanced.rawModelNames()
	}
	return p, err
}
func (s *server) getPolicy(w http.ResponseWriter, r *http.Request) {
	p, err := readPolicy(s.db)
	if err != nil {
		report(w, err)
		return
	}
	respond(w, 200, p)
}
func (s *server) putPolicy(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Advanced    *options `json:"advanced"`
		Version     int64    `json:"version"`
		Strategy    string   `json:"strategy"`
		Sticky      *int     `json:"stickySeconds"`
		SnapshotTTL int      `json:"snapshotTtlSeconds"`
		QuotaTTL    int      `json:"quotaTtlSeconds"`
	}
	if !decodeLimited(w, r, &req, 128<<10) {
		return
	}
	if req.Version < 1 || (req.Strategy != "earliest_expiry" && req.Strategy != "least_busy") || req.Sticky == nil || *req.Sticky < 0 || *req.Sticky > 86400 || req.SnapshotTTL < 15 || req.SnapshotTTL > 3600 || req.QuotaTTL < 15 || req.QuotaTTL > 86400 {
		report(w, invalid("请检查策略、版本和有效期"))
		return
	}
	p := policy{req.Advanced, req.Version + 1, req.Strategy, *req.Sticky, req.SnapshotTTL, req.QuotaTTL}
	if s.manage(w, r, "policy.update", "", func(tx *sql.Tx) error {
		prev, err := readPolicy(tx)
		if err != nil {
			return err
		}
		if p.Advanced == nil {
			p.Advanced = prev.Advanced
		} else if p.Advanced.LimitAction == "" {
			p.Advanced.LimitAction = prev.Advanced.LimitAction
			p.Advanced.AccountLimit = prev.Advanced.AccountLimit
		}
		p.Advanced.rawModelNames()
		if err := p.Advanced.validate(); err != nil {
			return err
		}
		res, err := tx.Exec(`UPDATE policy SET version=version+1,strategy=?,sticky=?,snapshot_ttl=?,quota_ttl=? WHERE id=1 AND version=?`, p.Strategy, p.Sticky, p.SnapshotTTL, p.QuotaTTL, req.Version)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n != 1 {
			return conflict("策略已被修改，请刷新后重试")
		}
		if _, err = tx.Exec(`UPDATE policy_options SET data=? WHERE id=1`, jsonText(p.Advanced)); err != nil {
			return err
		}
		if prev.Sticky != p.Sticky {
			if _, err = tx.Exec(`DELETE FROM affinity`); err != nil {
				return err
			}
			// Late receipts may still arrive for requests started under the old TTL.
			_, err = tx.Exec(`UPDATE executions SET sticky_hash='' WHERE receipt IS NULL AND sticky_hash!=''`)
		}
		return err
	}) {
		respond(w, 200, p)
	}
}

type apiKey struct {
	ID      string   `json:"keyId"`
	Name    string   `json:"name"`
	Prefix  string   `json:"prefix"`
	Models  []string `json:"models"`
	Revoked bool     `json:"isRevoked"`
}

func parseKey(row interface{ Scan(...any) error }) (apiKey, error) {
	var k apiKey
	var models string
	if err := row.Scan(&k.ID, &k.Name, &k.Prefix, &models, &k.Revoked); err != nil {
		return k, err
	}
	err := json.Unmarshal([]byte(models), &k.Models)
	k.Models = rawIDs(k.Models)
	return k, err
}

const keySQL = `SELECT id,name,prefix,models,revoked FROM api_keys `
const listKeysSQL = keySQL + `ORDER BY rowid DESC`
const activeKeySQL = keySQL + `WHERE hash=? AND revoked=0`

func (s *server) keys(w http.ResponseWriter, r *http.Request) {
	rows, err := s.db.Query(listKeysSQL)
	if err != nil {
		report(w, err)
		return
	}
	defer rows.Close()
	out := []apiKey{}
	for rows.Next() {
		k, err := parseKey(rows)
		if err != nil {
			report(w, err)
			return
		}
		out = append(out, k)
	}
	if err = rows.Err(); err != nil {
		report(w, err)
		return
	}
	respond(w, 200, out)
}
func (s *server) createKey(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Name   string   `json:"name"`
		Models []string `json:"models"`
	}
	if !decode(w, r, &req) {
		return
	}
	req.Name = strings.TrimSpace(req.Name)
	if req.Name == "" || utf8.RuneCountInString(req.Name) > 80 || len(req.Models) == 0 || len(req.Models) > 256 {
		report(w, invalid("请填写密钥名称和允许使用的模型"))
		return
	}
	seen := map[string]bool{}
	for i, m := range req.Models {
		m = strings.TrimPrefix(m, "cn:")
		req.Models[i] = m
		if strings.TrimSpace(m) != m || m == "" || m == "*" || strings.ContainsAny(m, "\r\n\x00") || utf8.RuneCountInString(m) > 160 || seen[m] {
			report(w, invalid("模型名称无效或重复"))
			return
		}
		seen[m] = true
	}
	secret := "mesh-" + token()
	k := apiKey{ID: "key_" + token()[:20], Name: req.Name, Prefix: secret[:12], Models: req.Models}
	if s.manage(w, r, "key.create", "", func(tx *sql.Tx) error {
		rules, err := readRequestPolicy(tx)
		if err != nil {
			return err
		}
		for _, m := range req.Models {
			if rules.denies(m) {
				return invalid("密钥中包含已被中控禁用的模型")
			}
		}
		_, err = tx.Exec(`INSERT INTO api_keys(id,name,prefix,models,hash) VALUES(?,?,?,?,?)`, k.ID, k.Name, k.Prefix, jsonText(k.Models), hashText(secret))
		return err
	}) {
		respond(w, 201, map[string]any{"key": k, "secret": secret})
	}
}
func (s *server) revokeKey(w http.ResponseWriter, r *http.Request) {
	if s.manage(w, r, "key.revoke", "", func(tx *sql.Tx) error {
		res, err := tx.Exec(`UPDATE api_keys SET revoked=1 WHERE id=?`, r.PathValue("id"))
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n != 1 {
			return missing("密钥不存在")
		}
		return nil
	}) {
		w.WriteHeader(204)
	}
}

// Display labels are administrator metadata, never sent to the worker or provider.
func (s *server) labelAccount(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Label *string `json:"label"`
	}
	if !decode(w, r, &req) {
		return
	}
	if req.Label == nil || utf8.RuneCountInString(*req.Label) > 48 || strings.ContainsAny(*req.Label, "\r\n\x00") {
		report(w, invalid("请输入 48 个字符以内的单行备注"))
		return
	}
	ref := r.PathValue("id")
	var node string
	if err := s.db.QueryRow(`SELECT node FROM accounts WHERE ref=?`, ref).Scan(&node); err != nil {
		report(w, err)
		return
	}
	if s.manage(w, r, "account.label", node, func(tx *sql.Tx) error {
		_, err := tx.Exec(`INSERT INTO account_labels(ref,label) VALUES(?,?) ON CONFLICT(ref) DO UPDATE SET label=excluded.label`, ref, strings.TrimSpace(*req.Label))
		return err
	}) {
		w.WriteHeader(http.StatusNoContent)
	}
}
func (s *server) toggleAccount(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Enabled *bool `json:"isEnabled"`
	}
	if !decode(w, r, &req) {
		return
	}
	if req.Enabled == nil {
		report(w, invalid("请指定调度开关"))
		return
	}
	ref := r.PathValue("id")
	action := "account.disable"
	if *req.Enabled {
		action = "account.enable"
	}
	var id string
	if err := s.db.QueryRow(`SELECT node FROM accounts WHERE ref=?`, ref).Scan(&id); err != nil {
		report(w, err)
		return
	}
	if s.manage(w, r, action, id, func(tx *sql.Tx) error {
		var state, blocked string
		if err := tx.QueryRow(`SELECT json_extract(info,'$.state'),blocked FROM accounts WHERE ref=?`, ref).Scan(&state, &blocked); err != nil {
			return err
		}
		// Enabling only resumes lease checks. A held credential still cannot dispatch
		// until explicit reauthorization replaces that generation.
		if *req.Enabled && (state == "restricted" || blocked == "restricted") {
			return conflict("该账号授权已过期或受限，无法强制启用")
		}
		if blocked == "removing" {
			return conflict("请完成账号移除")
		}
		if _, err := tx.Exec(`UPDATE accounts SET enabled=?,present=0 WHERE ref=? AND blocked!='removing'`, *req.Enabled, ref); err != nil {
			return err
		}
		if !*req.Enabled {
			if _, err := tx.Exec(`UPDATE auth_tasks SET terminal='denied' WHERE target=? AND terminal='' AND acquired=''`, ref); err != nil {
				return err
			}
		}
		_, err := tx.Exec(`DELETE FROM affinity WHERE account=?`, ref)
		return err
	}) {
		w.WriteHeader(204)
	}
}
func (s *server) packages(w http.ResponseWriter, r *http.Request) {
	var data sql.NullString
	err := s.db.QueryRow(`SELECT json_extract(info,'$.packages') FROM accounts WHERE ref=?`, r.PathValue("id")).Scan(&data)
	if errors.Is(err, sql.ErrNoRows) {
		report(w, missing("账号不存在"))
		return
	}
	if err != nil {
		report(w, err)
		return
	}
	if !data.Valid {
		respond(w, 200, nil)
		return
	}
	respond(w, 200, json.RawMessage(data.String))
}
