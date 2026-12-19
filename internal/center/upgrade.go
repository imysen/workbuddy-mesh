package center

import (
	"context"
	"net"
	"net/http"

	"strconv"
	"strings"
	"time"

	"workbuddymesh/internal/terminal"
)

type sshExecFunc func(ctx context.Context, target terminal.Target, command string) (string, error)

func (s *server) upgradeNode(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Force    bool   `json:"force"`
		Password string `json:"password"`
		Version  string `json:"version"`
		Mode     string `json:"mode"`
	}
	if !decode(w, r, &req) {
		return
	}
	id, ss := r.PathValue("id"), current(r)
	if !nodeID.MatchString(id) {
		fail(w, 400, "invalid_node", "节点 ID 无效")
		return
	}
	req.Version = strings.TrimSpace(req.Version)
	if req.Version != "" && !releaseID.MatchString(req.Version) {
		fail(w, 400, "invalid_version", "目标版本号格式无效")
		return
	}
	req.Mode = strings.TrimSpace(req.Mode)
	if req.Mode != "" && req.Mode != "systemd" && req.Mode != "docker" {
		fail(w, 400, "invalid_mode", "部署模式仅支持 systemd 或 docker")
		return
	}
	if !s.verify(w, req.Password, "node.upgrade", id, ss) {
		return
	}

	s.mu.Lock()
	if !s.validLocked(ss) {
		s.mu.Unlock()
		expired(w)
		return
	}
	if s.upgrading[id] {
		s.mu.Unlock()
		fail(w, 409, "upgrading", "该节点正在执行升级，请稍候")
		return
	}
	n, ok := s.target(w, id)
	if !ok {
		s.mu.Unlock()
		return
	}
	rel, detail := s.resolveRelease(req.Version)
	if rel == nil {
		s.mu.Unlock()
		fail(w, 409, "release_unavailable", detail)
		return
	}
	n.compareWorker(&rel.manifest)
	if !req.Force && (n.UpdateState == "current" || n.UpdateState == "ahead") {
		s.mu.Unlock()
		respond(w, 200, map[string]any{"ok": true, "skipped": true, "version": n.Version, "reason": n.UpdateState})
		return
	}
	s.upgrading[id] = true
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		delete(s.upgrading, id)
		s.mu.Unlock()
	}()

	// 放宽单次远程升级请求的写超时，避免拉取镜像或重启服务时被默认 30s 截断。
	_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(4 * time.Minute))

	wasEnabled := n.Enabled
	if wasEnabled {
		if _, err := s.db.Exec(`UPDATE nodes SET enabled=0 WHERE id=?`, id); err != nil {
			dbError(w, err)
			return
		}
		if !s.waitDrained(r.Context(), id, 15*time.Second) {
			_, _ = s.db.Exec(`UPDATE nodes SET enabled=1 WHERE id=?`, id)
			s.audit("node.upgrade", id, "failure")
			fail(w, 409, "busy", "节点仍有未结束的在途请求，已恢复原状态，请稍后重试")
			return
		}
	}

	cmd := buildVerifiedCommand(rel, "", true, req.Mode, true)
	target := terminal.Target{
		Address:       net.JoinHostPort(n.IP, strconv.Itoa(n.SSH.Port)),
		User:          n.SSH.User,
		HostKeySHA256: n.SSH.HostKey,
		KeyPath:       s.nodeKey(n),
	}
	execFn := s.sshExec
	if execFn == nil {
		execFn = terminal.Exec
	}
	execCtx, cancel := context.WithTimeout(r.Context(), 3*time.Minute)
	defer cancel()

	output, err := execFn(execCtx, target, cmd)
	if err != nil {
		s.audit("node.upgrade", id, "failure")
		respond(w, 502, map[string]any{
			"ok":              false,
			"errorCode":       "upgrade_failed",
			"message":         "升级失败，节点保持停用。请检查旧服务及原证书，恢复原身份后再启用；身份无法恢复时可在节点管理中废弃后重建。",
			"version":         rel.manifest.Version,
			"restoredEnabled": false,
			"output":          output,
		})
		return
	}

	restored := false
	if wasEnabled {
		if _, err := s.db.Exec(`UPDATE nodes SET enabled=1 WHERE id=?`, id); err == nil {
			restored = true
		}
	}
	s.audit("node.upgrade", id, "success")
	respond(w, 200, map[string]any{
		"ok":              true,
		"version":         rel.manifest.Version,
		"restoredEnabled": restored,
		"output":          output,
	})
}

func (s *server) waitDrained(ctx context.Context, nodeID string, timeout time.Duration) bool {
	deadline := time.Now().Add(timeout)
	for {
		var pending int
		err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM executions WHERE node=? AND released IS NULL`, nodeID).Scan(&pending)
		if err == nil && pending == 0 {
			return true
		}
		if time.Now().After(deadline) || ctx.Err() != nil {
			return false
		}
		select {
		case <-ctx.Done():
			return false
		case <-time.After(250 * time.Millisecond):
		}
	}
}
