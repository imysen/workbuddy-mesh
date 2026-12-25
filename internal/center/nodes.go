package center

import (
	"encoding/base64"
	"errors"
	"net/http"
	"regexp"
	"strings"
	"unicode/utf8"

	"modernc.org/sqlite"
)

var (
	nodeID  = regexp.MustCompile(`^[a-z][a-z0-9-]{0,39}$`)
	digest  = regexp.MustCompile(`^[0-9a-f]{64}$`)
	sshUser = regexp.MustCompile(`^[a-zA-Z_][a-zA-Z0-9_.-]{0,63}$`)
)

// 只有管理写请求经这里，审计与变更同时落盘。先串行化修改，再与终端的建立和撤销同步。
func (s *server) change(w http.ResponseWriter, r *http.Request, action, id, query string, args ...any) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.validLocked(current(r)) {
		expired(w)
		return
	}
	tx, err := s.db.BeginTx(r.Context(), nil)
	if err != nil {
		dbError(w, err)
		return
	}
	defer tx.Rollback()
	res, err := tx.Exec(query, args...)
	if err != nil {
		var e *sqlite.Error
		if errors.As(err, &e) && e.Code()&255 == 19 {
			fail(w, 409, "duplicate", "节点 ID、地址或证书指纹已经登记")
			return
		}
		dbError(w, err)
		return
	}
	if rows, _ := res.RowsAffected(); rows != 1 {
		var exists bool
		if err := tx.QueryRow(`SELECT EXISTS(SELECT 1 FROM nodes WHERE id=?)`, id).Scan(&exists); err != nil {
			dbError(w, err)
			return
		}
		if !exists {
			fail(w, 404, "not_found", "节点不存在")
			return
		}
		if action == "node.delete" {
			fail(w, 409, "enabled", "请先停用节点；持有账号归属或存在在途请求时不可删除")
		} else {
			fail(w, 409, "pinned", "该节点已确认，不能覆盖原证书")
		}
		return
	}
	if err := record(tx, action, id, "success"); err != nil {
		dbError(w, err)
		return
	}
	var rollback, done func()
	if action == "node.delete" {
		if s.upgrading[id] {
			fail(w, 409, "busy", "节点正在升级")
			return
		}
		rollback, done, err = s.detach(tx, id)
		if err != nil {
			fail(w, 409, "peer_remove", "无法安全移除 peer，请检查 helper 和 wg0 配置")
			return
		}
	}
	if err := tx.Commit(); err != nil {
		if rollback != nil {
			rollback()
		}
		dbError(w, err)
		return
	}
	if done != nil {
		done()
	}
	if action == "node.delete" || action == "ssh.configure" {
		s.revokeLocked("", id)
	}
	if action == "node.delete" {
		w.WriteHeader(204)
		return
	}
	n, err := s.getNode(id)
	if err != nil {
		dbError(w, err)
		return
	}
	status := 200
	if action == "node.create" {
		status = 201
	}
	respond(w, status, n)
}
func validNodeName(name string) bool {
	return name != "" && utf8.RuneCountInString(name) <= 80 && !strings.ContainsAny(name, "\r\n\x00")
}

func (s *server) renameNode(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Name string `json:"name"`
	}
	if !decode(w, r, &req) {
		return
	}
	name := strings.TrimSpace(req.Name)
	if !validNodeName(name) {
		fail(w, 400, "invalid_name", "节点名称须为 1 至 80 个字符，不能包含换行或空字符")
		return
	}
	id := r.PathValue("id")
	s.change(w, r, "node.rename", id, `UPDATE nodes SET name=? WHERE id=?`, name, id)
}

func validRemark(remark string) bool {
	return utf8.RuneCountInString(remark) <= 256 && !strings.ContainsRune(remark, '\x00')
}

func (s *server) setNodeRemark(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Remark *string `json:"remark"`
	}
	if !decode(w, r, &req) {
		return
	}
	if req.Remark == nil || !validRemark(strings.TrimSpace(*req.Remark)) {
		fail(w, 400, "invalid_remark", "请提供不超过 256 个字符的备注，留空可清除")
		return
	}
	id := r.PathValue("id")
	s.change(w, r, "node.remark", id, `UPDATE nodes SET remark=? WHERE id=?`, strings.TrimSpace(*req.Remark), id)
}

func (s *server) create(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ID     string `json:"nodeId"`
		Name   string `json:"name"`
		Remark string `json:"remark"`
		IP     string `json:"wireGuardIp"`
		Auto   bool   `json:"auto"`
	}
	if !decode(w, r, &req) {
		return
	}
	req.Name = strings.TrimSpace(req.Name)
	if !nodeID.MatchString(req.ID) || !validNodeName(req.Name) {
		fail(w, 400, "invalid_node", "检查节点名称和 ID，ID 须以小写字母开头，仅允许小写字母、数字和短横线")
		return
	}
	req.Remark = strings.TrimSpace(req.Remark)
	if !validRemark(req.Remark) {
		fail(w, 400, "invalid_remark", "备注不能超过 256 个字符或包含空字符")
		return
	}
	if req.Auto {
		s.issueEnrollment(w, r, req.ID, req.Name, req.Remark, false)
		return
	}
	if !s.allowed(req.IP) {
		fail(w, 400, "invalid_ip", "请输入中控允许的 WireGuard 节点地址，不能使用中控本机地址")
		return
	}
	s.change(w, r, "node.create", req.ID, `INSERT INTO nodes(id,name,ip,remark) VALUES(?,?,?,?)`, req.ID, req.Name, req.IP, req.Remark)
}
func (s *server) update(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if r.Method == "DELETE" {
		s.change(w, r, "node.delete", id, `DELETE FROM nodes WHERE id=? AND enabled=0 AND NOT EXISTS(SELECT 1 FROM accounts WHERE node=nodes.id) AND NOT EXISTS(SELECT 1 FROM executions WHERE node=nodes.id AND released IS NULL)`, id)
		return
	}
	var req struct {
		Enabled *bool `json:"isEnabled"`
	}
	if !decode(w, r, &req) {
		return
	}
	if req.Enabled == nil {
		fail(w, 400, "invalid_state", "请指定节点状态")
		return
	}
	action := "node.disable"
	if *req.Enabled {
		action = "node.enable"
	}
	s.change(w, r, action, id, `UPDATE nodes SET enabled=? WHERE id=?`, *req.Enabled, id)
}
func (s *server) confirm(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Pin string `json:"certificateSha256"`
	}
	if !decode(w, r, &req) {
		return
	}
	req.Pin = strings.ToLower(strings.TrimSpace(req.Pin))
	if !digest.MatchString(req.Pin) || req.Pin == s.pin {
		fail(w, 400, "invalid_pin", "请填写节点生成的 64 位证书指纹")
		return
	}
	id := r.PathValue("id")
	s.change(w, r, "node.confirm", id, `UPDATE nodes SET pin=? WHERE id=? AND (pin IS NULL OR pin=?)`, req.Pin, id, req.Pin)
}
func (s *server) configure(w http.ResponseWriter, r *http.Request) {
	var req struct {
		User     string `json:"user"`
		Port     int    `json:"port"`
		Pin      string `json:"hostKeySha256"`
		Enabled  *bool  `json:"enabled"`
		Password string `json:"password"`
	}
	if !decode(w, r, &req) {
		return
	}
	id := r.PathValue("id")
	if !nodeID.MatchString(id) {
		fail(w, 400, "invalid_node", "节点 ID 无效")
		return
	}
	raw, prefix := strings.CutPrefix(req.Pin, "SHA256:")
	pin, err := base64.RawStdEncoding.Strict().DecodeString(raw)
	if req.Enabled == nil || !sshUser.MatchString(req.User) || req.Port < 1 || req.Port > 65535 || ((*req.Enabled || req.Pin != "") && (!prefix || len(raw) != 43 || err != nil || len(pin) != 32)) {
		fail(w, 400, "invalid_ssh", "请检查 SSH 用户、端口和 SHA256 主机指纹")
		return
	}
	if !s.verify(w, req.Password, "ssh.configure", id, current(r)) {
		return
	}
	s.change(w, r, "ssh.configure", id, `UPDATE nodes SET ssh_user=?,ssh_port=?,ssh_key=?,ssh_enabled=? WHERE id=?`, req.User, req.Port, req.Pin, *req.Enabled, id)
}
