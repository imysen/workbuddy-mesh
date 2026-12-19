package center

import (
	"context"
	"database/sql"
	"net/http"
	"time"
	p "workbuddymesh/internal/protocol"
)

// Preserve execution history; never send an erasure request to a different owner.
func forget(tx *sql.Tx, ref string) error {
	for _, q := range []string{`DELETE FROM account_labels WHERE ref=?`, `DELETE FROM affinity WHERE account=?`, `DELETE FROM auth_tasks WHERE target=?1 OR acquired=?1`, `DELETE FROM accounts WHERE ref=?`} {
		if _, err := tx.Exec(q, ref); err != nil {
			return err
		}
	}
	return nil
}
func (s *server) removeAccount(w http.ResponseWriter, r *http.Request) {
	ref := r.PathValue("id")
	var req struct {
		Password string `json:"password"`
		Owner    int64  `json:"ownerEpoch"`
	}
	if !decode(w, r, &req) || !s.verify(w, req.Password, "account.remove", ref, current(r)) {
		return
	}
	in := p.CatalogRequest{AccountRef: ref, OwnerEpoch: req.Owner}
	var n node
	if !s.manage(w, r, "account.purge.request", ref, func(tx *sql.Tx) error {
		if err := tx.QueryRow(`SELECT n.id,n.ip,n.pin,r.epoch FROM accounts a JOIN nodes n ON n.id=a.node JOIN runtime r ON r.node=n.id WHERE a.ref=? AND a.owner=? AND a.enabled=0 AND NOT EXISTS(SELECT 1 FROM executions WHERE account=a.ref AND released IS NULL)`, ref, req.Owner).Scan(&n.ID, &n.IP, &n.Pin, &in.Epoch); err != nil {
			return conflict("请先停用账号，等待请求结束并确认归属版本")
		}
		if s.upgrading[n.ID] {
			return conflict("节点正在升级")
		}
		_, err := tx.Exec(`UPDATE accounts SET blocked='removing' WHERE ref=?`, ref)
		return err
	}) {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 6*time.Second)
	defer cancel()
	resp, err := s.call(ctx, n, "accounts/purge", in)
	if err == nil {
		defer resp.Body.Close()
	}
	if err != nil || resp.StatusCode != 204 {
		report(w, conflict("节点未确认清除，保留绑定并暂停使用。请确认节点在线、Worker 已更新且无在途任务后重试移除"))
		return
	}
	if s.manage(w, r, "account.remove", ref, func(tx *sql.Tx) error {
		var ok bool
		if err := tx.QueryRow(`SELECT EXISTS(SELECT 1 FROM accounts WHERE ref=? AND node=? AND owner=? AND enabled=0 AND blocked='removing')`, ref, n.ID, req.Owner).Scan(&ok); err != nil {
			return err
		}
		if !ok {
			return conflict("绑定状态已变化，请刷新")
		}
		return forget(tx, ref)
	}) {
		w.WriteHeader(204)
	}
}

// Disaster recovery only. This revokes trust; it cannot erase an offline disk.
func (s *server) retireNode(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	var req struct {
		Password string `json:"password"`
		Confirm  string `json:"confirm"`
		Pin      string `json:"certificateSha256"`
	}
	if !decode(w, r, &req) {
		return
	}
	if req.Confirm != id || !digest.MatchString(req.Pin) {
		report(w, invalid("请核对节点 ID 和证书"))
		return
	}
	if !s.verify(w, req.Password, "node.retire", id, current(r)) {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.validLocked(current(r)) {
		expired(w)
		return
	}
	if s.upgrading[id] {
		report(w, conflict("节点正在升级"))
		return
	}
	var undo, done func()
	err := s.write(r, func(tx *sql.Tx) error {
		res, err := tx.Exec(`DELETE FROM nodes WHERE id=? AND pin=? AND enabled=0 AND NOT EXISTS(SELECT 1 FROM executions WHERE node=nodes.id AND released IS NULL) AND NOT EXISTS(SELECT 1 FROM accounts WHERE node=nodes.id AND lease>?)`, id, req.Pin, time.Now().UnixMilli())
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n != 1 {
			return conflict("请核实证书并停用节点，等待在途请求及最后租约结束（约 60 秒）")
		}
		for _, q := range []string{`DELETE FROM account_labels WHERE ref IN (SELECT ref FROM accounts WHERE node=?)`, `DELETE FROM affinity WHERE account IN (SELECT ref FROM accounts WHERE node=?)`, `DELETE FROM accounts WHERE node=?`} {
			if _, err = tx.Exec(q, id); err != nil {
				return err
			}
		}
		if err = record(tx, "node.retire", id, "success"); err != nil {
			return err
		}
		undo, done, err = s.detach(tx, id)
		if err != nil {
			return conflict("未能移除受管 peer，已保留节点绑定，请检查 helper")
		}
		return nil
	})
	if err != nil {
		if undo != nil {
			undo()
		}
		report(w, err)
		return
	}
	if done != nil {
		done()
	}
	s.revokeLocked("", id)
	w.WriteHeader(204)
}
