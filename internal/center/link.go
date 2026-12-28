package center

import (
	"crypto/ed25519"
	"crypto/hmac"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"io"
	"mime"
	"net/http"
	"time"

	p "workbuddymesh/internal/protocol"
)

func readInternal(w http.ResponseWriter, r *http.Request, v any) bool {
	typ, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
	b, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 2<<20))
	if typ != "application/json" || err != nil || p.Decode(b, v) != nil {
		fail(w, 422, "invalid_protocol", "协议字段无效")
		return false
	}
	return true
}
func (s *server) peerWrite(r *http.Request, node string, needEnabled bool, f func(*sql.Tx, bool) error) error {
	if r.TLS == nil || len(r.TLS.PeerCertificates) != 1 {
		return denied()
	}
	leaf := r.TLS.PeerCertificates[0]
	if leaf.Subject.CommonName != node || len(leaf.IPAddresses) != 1 || !s.allowed(leaf.IPAddresses[0].String()) || time.Now().After(leaf.NotAfter) {
		return denied()
	}
	return s.write(r, func(tx *sql.Tx) error {
		var enabled bool
		err := tx.QueryRow(`SELECT enabled FROM nodes WHERE id=? AND pin=? AND ip=?`, node, fingerprint(leaf.Raw), leaf.IPAddresses[0].String()).Scan(&enabled)
		if errors.Is(err, sql.ErrNoRows) || needEnabled && !enabled {
			return denied()
		}
		if err != nil {
			return err
		}
		return f(tx, enabled)
	})
}
func (s *server) openBoot(w http.ResponseWriter, r *http.Request) {
	var in p.NodeSessionRequest
	if !readInternal(w, r, &in) {
		return
	}
	out := p.NodeSessionResponse{NodeID: in.NodeID}
	err := s.peerWrite(r, in.NodeID, false, func(tx *sql.Tx, enabled bool) error {
		if stamp := r.Header.Get("X-Mesh-Time"); stamp != "" {
			sent, err := time.Parse(time.RFC3339Nano, stamp)
			if err != nil {
				return invalid("时钟信息不合法")
			}
			offset := sent.Sub(time.Now())
			if offset.Abs() > 5*time.Second {
				if _, err = tx.Exec(`INSERT OR REPLACE INTO clock_alerts(node,offset_ms) VALUES(?,?)`, in.NodeID, offset.Milliseconds()); err != nil {
					return err
				}
				enabled = false
				if _, err = tx.Exec(`UPDATE accounts SET present=0 WHERE node=?`, in.NodeID); err != nil {
					return err
				}
			} else if _, err = tx.Exec(`DELETE FROM clock_alerts WHERE node=?`, in.NodeID); err != nil {
				return err
			}
		}
		out.IsEnabled = enabled
		var epoch, prev int64
		if err := tx.QueryRow(`SELECT coalesce((SELECT epoch FROM runtime WHERE node=?),0),coalesce((SELECT epoch FROM boots WHERE node=? AND boot=?),0)`, in.NodeID, in.NodeID, in.BootID).Scan(&epoch, &prev); err != nil {
			return err
		}
		if prev > 0 && prev == epoch {
			out.Epoch = prev
			return nil
		}
		if prev != 0 || epoch != in.ExpectedEpoch {
			return conflict("启动代次冲突")
		}
		out.Epoch = epoch + 1
		if _, err := tx.Exec(`INSERT INTO boots VALUES(?,?,?)`, in.NodeID, in.BootID, out.Epoch); err != nil {
			return err
		}
		if _, err := tx.Exec(`INSERT OR REPLACE INTO runtime(node,epoch) VALUES(?,?)`, in.NodeID, out.Epoch); err != nil {
			return err
		}
		if _, err := tx.Exec(`UPDATE accounts SET present=0 WHERE node=?`, in.NodeID); err != nil {
			return err
		}
		return record(tx, "worker.start", in.NodeID, "success")
	})
	if err != nil {
		report(w, err)
		return
	}
	w.Header().Set("X-Mesh-Account-Names", "1")
	w.Header().Set("X-Mesh-Review-Result", "1")
	w.Header().Set("X-Mesh-Model-Limits", "1")
	respond(w, 200, out)
}
func (s *server) acquire(w http.ResponseWriter, r *http.Request) {
	var in p.OwnershipRequest
	if !readInternal(w, r, &in) {
		return
	}
	var out p.OwnershipResponse
	// Serialize a first claim with logout, session rotation and admin cancellation.
	// Ordinary lease renewals and receipt delivery never require a browser.
	if in.AuthorizationID != "" {
		s.mu.Lock()
	}
	err := s.peerWrite(r, in.NodeID, true, func(tx *sql.Tx, _ bool) error {
		if in.AuthorizationID != "" {
			var admin, acquired string
			if err := tx.QueryRow(`SELECT admin_hash, acquired FROM auth_tasks WHERE id=? AND node=?`, in.AuthorizationID, in.NodeID).Scan(&admin, &acquired); err != nil {
				return err
			}
			// Replaying a committed claim recovers a lost reply and creates no
			// new binding. In that case claim() still verifies tag and owner.
			if acquired == "" && !s.activeInitiatorLocked(admin) {
				return conflict("扫码会话已结束，请重新登录后获取二维码")
			}
		}
		var err error
		out, err = claim(tx, in, time.Now().UTC())
		return err
	})
	if in.AuthorizationID != "" {
		s.mu.Unlock()
	}
	if err != nil {
		report(w, err)
		return
	}
	respond(w, 200, out)
}

func (s *server) activeInitiatorLocked(adminHash string) bool {
	for _, ss := range s.sessions {
		if ss.Auth && s.validLocked(ss) && hashText(ss.id) == adminHash {
			return true
		}
	}
	return false
}

func claim(tx *sql.Tx, in p.OwnershipRequest, now time.Time) (p.OwnershipResponse, error) {
	out := p.OwnershipResponse{NodeID: in.NodeID, Epoch: in.Epoch, AccountRef: in.AccountRef, OwnerEpoch: in.OwnerEpoch, LeaseUntil: utc(now.Add(60 * time.Second).UnixMilli())}
	var epoch int64
	if err := tx.QueryRow(`SELECT epoch FROM runtime WHERE node=?`, in.NodeID).Scan(&epoch); err != nil || epoch != in.Epoch {
		return out, conflict("当前进程代次已变化")
	}
	var skew bool
	if err := tx.QueryRow(`SELECT EXISTS(SELECT 1 FROM clock_alerts WHERE node=?)`, in.NodeID).Scan(&skew); err != nil {
		return out, err
	}
	if skew {
		return out, conflict("请核对节点和中控时间")
	}
	if in.AuthorizationID == "" {
		res, err := tx.Exec(`UPDATE accounts SET lease=?,epoch=? WHERE enabled=1 AND ref=? AND node=? AND tag=? AND owner=? AND (epoch=? OR lease<=?)`, out.LeaseUntil.UnixMilli(), in.Epoch, in.AccountRef, in.NodeID, in.IdentityTag, in.OwnerEpoch, in.Epoch, now.UnixMilli())
		if err != nil {
			return out, err
		}
		if n, _ := res.RowsAffected(); n != 1 {
			return out, conflict("账号归属不符或原进程租约尚未到期")
		}
		return out, nil
	}
	var acquired string
	var version int64
	err := tx.QueryRow(`SELECT acquired,acquired_owner FROM auth_tasks WHERE id=? AND node=? AND epoch=? AND target=? AND owner=? AND expires>? AND terminal IN ('','authorized')`, in.AuthorizationID, in.NodeID, in.Epoch, in.AccountRef, in.OwnerEpoch, now.UnixMilli()).Scan(&acquired, &version)
	if errors.Is(err, sql.ErrNoRows) {
		return out, conflict("授权任务不存在或已结束")
	}
	if err != nil {
		return out, err
	}
	if acquired != "" {
		var lease int64
		if err = tx.QueryRow(`SELECT lease FROM accounts WHERE ref=? AND node=? AND owner=? AND tag=? AND epoch=?`, acquired, in.NodeID, version, in.IdentityTag, in.Epoch).Scan(&lease); err != nil {
			return out, conflict("授权身份或版本冲突")
		}
		out.AccountRef = acquired
		out.OwnerEpoch = version
		out.LeaseUntil = utc(lease)
		return out, nil
	}
	if in.AccountRef == "" {
		if err := checkAccountLimit(tx, in.NodeID, false, now); err != nil {
			return out, err
		}
		out.AccountRef = "acct_" + token()[:16]
	}
	out.OwnerEpoch++
	initial := p.Account{AccountRef: out.AccountRef, OwnerEpoch: out.OwnerEpoch, State: "unavailable", Models: []string{}}
	var result sql.Result
	if in.AccountRef == "" {
		result, err = tx.Exec(`INSERT INTO accounts(ref,node,tag,owner,epoch,lease,generated,info) VALUES(?,?,?,?,?,?,?,?) ON CONFLICT(tag) DO NOTHING`, out.AccountRef, in.NodeID, in.IdentityTag, out.OwnerEpoch, in.Epoch, out.LeaseUntil.UnixMilli(), now.UnixMilli(), jsonText(initial))
	} else {
		result, err = tx.Exec(`UPDATE accounts SET owner=?,epoch=?,lease=?,info=?,present=0,generated=?,observed=0,blocked='' WHERE ref=? AND node=? AND owner=? AND tag=? AND (epoch=? OR lease<=?) AND enabled=1 AND blocked!='restricted' AND NOT EXISTS(SELECT 1 FROM executions WHERE account=accounts.ref AND released IS NULL)`, out.OwnerEpoch, in.Epoch, out.LeaseUntil.UnixMilli(), jsonText(initial), now.UnixMilli(), in.AccountRef, in.NodeID, in.OwnerEpoch, in.IdentityTag, in.Epoch, now.UnixMilli())
	}
	if err != nil {
		return out, err
	}
	if n, _ := result.RowsAffected(); n != 1 {
		return out, conflict("该身份已登记、处于限制状态或仍在使用")
	}
	if _, err = tx.Exec(`UPDATE auth_tasks SET acquired=?,acquired_owner=? WHERE id=?`, out.AccountRef, out.OwnerEpoch, in.AuthorizationID); err != nil {
		return out, err
	}
	if err := queueLoginCheckin(tx, out.AccountRef, now); err != nil {
		return out, err
	}
	return out, record(tx, "account.claim", in.NodeID, "success")
}
func (s *server) snapshot(w http.ResponseWriter, r *http.Request) {
	var in p.Snapshot
	if !readInternal(w, r, &in) {
		return
	}
	var capLimit, emptySeconds int
	sig := hashText(jsonText(in))
	err := s.peerWrite(r, in.NodeID, true, func(tx *sql.Tx, _ bool) error {
		pol, err := readPolicy(tx)
		if err != nil {
			return err
		}
		capLimit = workerConcurrency(pol.Advanced.Concurrency, in.Capacity)
		emptySeconds = pol.Advanced.EmptySeconds
		var seq, generated int64
		var old string
		if err := tx.QueryRow(`SELECT seq,digest,generated FROM runtime WHERE node=? AND epoch=?`, in.NodeID, in.Epoch).Scan(&seq, &old, &generated); err != nil {
			return conflict("节点已重启")
		}
		if seq == in.Sequence && old == sig {
			return nil
		}
		now := time.Now()
		if in.Sequence <= seq || in.GeneratedAt.UnixMilli() < generated || in.GeneratedAt.After(now.Add(5*time.Second)) || in.GeneratedAt.Before(now.Add(-1*time.Minute)) {
			return conflict("拒绝过期或乱序快照")
		}
		if _, err := tx.Exec(`UPDATE accounts SET present=0 WHERE node=?`, in.NodeID); err != nil {
			return err
		}
		for _, a := range in.Accounts {
			// A snapshot may already be on the wire when an administrator disables the account.
			var enabled bool
			var previous string
			var lastObserved int64
			err := tx.QueryRow(`SELECT enabled,info,observed FROM accounts WHERE ref=? AND node=? AND owner=?`, a.AccountRef, in.NodeID, a.OwnerEpoch).Scan(&enabled, &previous, &lastObserved)
			if errors.Is(err, sql.ErrNoRows) {
				return conflict("快照中的账号不属于当前租约")
			}
			if err != nil {
				return err
			}
			if !enabled {
				continue
			}
			var observed int64
			if a.QuotaObservedAt != nil {
				observed = a.QuotaObservedAt.UnixNano()
			}
			for _, batch := range a.Packages {
				if batch.RemainingCredits != nil && !decimal.MatchString(*batch.RemainingCredits) {
					return invalid("积分精度超出范围")
				}
			}
			res, err := tx.Exec(`UPDATE accounts SET info=?,present=1,observed=max(observed,?),generated=?,
    blocked=CASE WHEN ?='restricted' THEN 'restricted' WHEN ? IN ('expired','session_dead','revoked','renew_rejected') AND blocked='' THEN ? ELSE blocked END
    WHERE ref=? AND node=? AND epoch=? AND owner=? AND lease>? AND (observed<=? OR ?=0)`, jsonText(a), observed, in.GeneratedAt.UnixMilli(), a.State, a.State, a.State, a.AccountRef, in.NodeID, in.Epoch, a.OwnerEpoch, now.UnixMilli(), observed, observed)
			if err != nil {
				return err
			}
			if n, _ := res.RowsAffected(); n != 1 {
				return conflict("快照中的账号不属于当前租约，或余额观测已过期")
			}
			if observed > lastObserved && lastObserved != 0 {
				if err := recordCreditChange(tx, previous, a); err != nil {
					return err
				}
			}
		}
		_, err = tx.Exec(`UPDATE runtime SET seq=?,digest=?,generated=?,state=?,models=?,capacity=?,in_flight=? WHERE node=?`, in.Sequence, sig, in.GeneratedAt.UnixMilli(), in.State, jsonText(in.Models), in.Capacity, in.InFlight, in.NodeID)
		return err
	})
	if err != nil {
		report(w, err)
		return
	}
	w.Header().Set("X-Mesh-Empty-Seconds", jsonText(emptySeconds))
	w.Header().Set("X-Mesh-Concurrency", jsonText(capLimit))
	w.WriteHeader(204)
}

// Each enrolled worker derives the same pseudonym for a subject without
// transmitting an upstream ID or requiring a shared secret in install.sh.
func (s *server) identityKey(w http.ResponseWriter, r *http.Request) {
	var in struct {
		NodeID string `json:"nodeId"`
		Epoch  int64  `json:"epoch"`
	}
	if !readInternal(w, r, &in) {
		return
	}
	err := s.peerWrite(r, in.NodeID, true, func(tx *sql.Tx, _ bool) error {
		var present int
		if tx.QueryRow(`SELECT 1 FROM runtime WHERE node=? AND epoch=?`, in.NodeID, in.Epoch).Scan(&present) != nil {
			return denied()
		}
		return nil
	})
	if err != nil {
		report(w, err)
		return
	}
	signingKey, ok := s.pair.PrivateKey.(ed25519.PrivateKey)
	if !ok {
		report(w, denied())
		return
	}
	digest := hmac.New(sha256.New, signingKey.Seed())
	digest.Write([]byte("workbuddy-mesh/cn/unique-principal/v1"))
	w.Header().Set("Cache-Control", "no-store")
	respond(w, 200, map[string]string{"key": hex.EncodeToString(digest.Sum(nil))})
}
