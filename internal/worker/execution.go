package worker

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"slices"
	"strings"
	"time"
	p "workbuddymesh/internal/protocol"
)

func (e *engine) lookup(w http.ResponseWriter, r *http.Request) {
	var progress, receipt []byte
	err := e.db.QueryRow(`SELECT progress,receipt FROM executions WHERE id=?`, r.PathValue("id")).Scan(&progress, &receipt)
	if errors.Is(err, sql.ErrNoRows) {
		bad(w, 404, "notFound")
		return
	}
	if err != nil {
		bad(w, 503, "storage")
		return
	}
	if receipt != nil {
		reply(w, 200, json.RawMessage(receipt))
	} else {
		reply(w, 202, json.RawMessage(progress))
	}
}
func finalRecord(v p.ExecutionProgress, actual, outcome, code string, usage *p.Usage) p.ExecutionReceipt {
	r := p.ExecutionReceipt{ExecutionID: v.ExecutionID, RequestID: v.RequestID, NodeID: v.NodeID, Epoch: v.Epoch, AccountRef: v.AccountRef, OwnerEpoch: v.OwnerEpoch, Phase: v.Phase, Outcome: outcome, FinishedAt: time.Now().UTC(), Usage: usage}
	if actual != "" {
		r.ActualAccountRef = &actual
	}
	if code != "" {
		r.ErrorCode = &code
	}
	return r
}
func (e *engine) persist(rec p.ExecutionReceipt) error {
	if err := rec.Validate(); err != nil {
		return err
	}
	raw, err := json.Marshal(rec)
	if err != nil {
		return err
	}
	res, err := e.db.Exec(`UPDATE executions SET receipt=? WHERE id=? AND receipt IS NULL`, raw, rec.ExecutionID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return errors.New("执行记录已终结或不存在")
	}
	signal(e.receipts)
	return nil
}
func (e *engine) recoverExecutions() error {
	rows, err := e.db.Query(`SELECT progress,actual FROM executions WHERE receipt IS NULL`)
	if err != nil {
		return err
	}
	defer rows.Close()
	var pending []p.ExecutionReceipt
	for rows.Next() {
		var data []byte
		var actual string
		var v p.ExecutionProgress
		if err = rows.Scan(&data, &actual); err != nil {
			return err
		}
		if err = p.Decode(data, &v); err != nil {
			return err
		}
		outcome := "unknown"
		if v.Phase == "before_send" {
			outcome = "rejected"
			actual = ""
		}
		pending = append(pending, finalRecord(v, actual, outcome, "workerRestarted", nil))
	}
	if err = rows.Err(); err != nil {
		return err
	}
	rows.Close()
	for _, rec := range pending {
		if err = e.persist(rec); err != nil {
			return err
		}
	}
	return nil
}
func (e *engine) deliveryLoop(ctx context.Context) {
	tick := time.NewTicker(5 * time.Second)
	defer tick.Stop()
	for ctx.Err() == nil {
		now := time.Now().Unix()
		_, _ = e.db.Exec(`DELETE FROM executions WHERE acknowledged=1 AND expires<?`, now)
		for range 32 {
			var id string
			var raw []byte
			if e.db.QueryRow(`SELECT id,receipt FROM executions WHERE acknowledged=0 AND receipt IS NOT NULL AND retry_at<=? ORDER BY retry_at,rowid LIMIT 1`, now).Scan(&id, &raw) != nil {
				break
			}
			status, err := e.post(ctx, "receipts", json.RawMessage(raw), nil)
			if ctx.Err() != nil {
				return
			}
			if err == nil && status == 204 {
				_, err = e.db.Exec(`UPDATE executions SET acknowledged=1 WHERE id=?`, id)
			} else {
				delay := int64(15)
				if status == 409 || status == 404 {
					delay = 3600
				}
				_, err = e.db.Exec(`UPDATE executions SET retry_at=? WHERE id=?`, now+delay, id)
			}
			if err != nil {
				break
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		case <-e.receipts:
		}
	}
}
func usable(a *localAccount, now time.Time) bool {
	if a.Observed == nil {
		return false
	}
	for _, b := range a.Packages {
		if b.RemainingCredits != nil && strings.Trim(*b.RemainingCredits, "0.") != "" && (b.ExpiresAt == nil || b.ExpiresAt.After(now)) {
			return true
		}
	}
	return false
}
func (e *engine) register(in p.ExecutionRequest, progress p.ExecutionProgress) failure {
	data, _ := json.Marshal(in)
	sum := sha256.Sum256(data)
	hash := hex.EncodeToString(sum[:])
	now := time.Now()
	raw, _ := json.Marshal(progress)
	expiry := max(now.Add(24*time.Hour).Unix(), in.Deadline.Add(time.Minute).Unix())
	res, err := e.db.Exec(`INSERT OR IGNORE INTO executions(id,fingerprint,expires,progress) VALUES(?,?,?,?)`, in.ExecutionID, hash, expiry, raw)
	if err != nil {
		return failure{"storage", 503, 0}
	}
	if n, _ := res.RowsAffected(); n == 0 {
		var prior string
		if e.db.QueryRow(`SELECT fingerprint FROM executions WHERE id=?`, in.ExecutionID).Scan(&prior) != nil {
			return failure{"storage", 503, 0}
		}
		if prior != hash {
			return failure{"executionConflict", 409, 0}
		}
		return failure{"duplicateExecution", 409, 0}
	}
	return failure{}
}
func (e *engine) mark(v p.ExecutionProgress, actual string) error {
	data, _ := json.Marshal(v)
	res, err := e.db.Exec(`UPDATE executions SET progress=?,actual=? WHERE id=? AND receipt IS NULL`, data, actual, v.ExecutionID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return errors.New("执行已终结")
	}
	return nil
}
func (e *engine) take(in p.ExecutionRequest, model string, v *p.ExecutionProgress) (*localAccount, credential, failure) {
	e.mu.Lock()
	defer e.mu.Unlock()
	now := time.Now()
	a := e.state.Accounts[in.AccountRef]
	fail := func(code string, status int) (*localAccount, credential, failure) {
		return nil, credential{}, failure{code, status, 0}
	}
	if !in.Deadline.After(now) || in.Deadline.After(now.Add(6*time.Minute)) {
		return fail("invalidDeadline", 504)
	}
	if !e.activeLocked() || in.Epoch != e.state.Epoch || a == nil || a.Ref != in.AccountRef || in.OwnerEpoch != a.Owner || !a.leased(now) {
		return fail("staleOwner", 409)
	}
	if e.total >= nodeCapacity || a.inFlight > 0 || a.refreshing {
		return fail("capacity", 429)
	}
	if a.Limited[model].After(now) {
		return fail("modelLimited", 429)
	}
	if a.State != "ready" || e.adapter == nil || !slices.Contains(a.Models, model) || !usable(a, now) || a.Secret.ExpiresAt != nil && !a.Secret.ExpiresAt.After(now.Add(leaseMargin)) {
		return fail("accountUnavailable", 503)
	}
	next := *v
	next.Phase = "sent"
	if err := e.mark(next, a.Ref); err != nil {
		return fail("storage", 503)
	}
	*v = next
	e.total++
	a.inFlight++
	return a, a.Secret, failure{}
}
func (e *engine) execute(w http.ResponseWriter, r *http.Request) {
	var in p.ExecutionRequest
	if !readJSON(w, r, 6*p.MaxRequestBytes+16384, &in) {
		return
	}
	if in.NodeID != e.svc.cfg.NodeID {
		bad(w, 403, "wrongNode")
		return
	}
	v := p.ExecutionProgress{ExecutionID: in.ExecutionID, RequestID: in.RequestID, AccountRef: in.AccountRef, OwnerEpoch: in.OwnerEpoch, NodeID: in.NodeID, Epoch: in.Epoch, Phase: "before_send"}
	if f := e.register(in, v); f.code != "" {
		reject(w, f, v.Phase)
		return
	}
	meta, err := p.ValidateRequest(in.Operation, in.Payload)
	if err != nil {
		bad(w, 400, "invalidRequest")
		return
	}
	a, c, f := e.take(in, meta.Model, &v)
	if f.code != "" {
		if err := e.persist(finalRecord(v, "", "rejected", f.code, nil)); err != nil {
			bad(w, 503, "storage")
			return
		}
		reject(w, f, v.Phase)
		return
	}
	ctx, cancel := context.WithDeadline(r.Context(), in.Deadline)
	defer cancel()
	controller := http.NewResponseController(w)
	_ = controller.SetWriteDeadline(in.Deadline.Add(5 * time.Second))
	var usage *p.Usage
	outcome := "unknown"
	f = failure{"outcomeUnknown", 502, 0}
	defer func() {
		if ctx.Err() != nil && outcome != "succeeded" {
			outcome = "unknown"
			f = failure{"clientDisconnected", 502, 0}
		}
		rec := finalRecord(v, a.Ref, outcome, f.code, usage)
		rec.RetryAfterSeconds = f.wait
		e.mu.Lock()
		defer e.mu.Unlock()
		a.inFlight--
		e.total--
		if f.code == "modelLimited" {
			if a.Limited == nil {
				a.Limited = map[string]time.Time{}
			}
			a.Limited[meta.Model] = time.Now().Add(time.Duration(f.wait) * time.Second)
			_ = e.saveLocked()
		} else if outcome == "succeeded" {
			a.NeedsBalance = true
			_ = e.saveLocked()
		} else if f.code != "" && f.code != "clientDisconnected" {
			a.fail(f)
			_ = e.saveLocked()
		}
		if err := e.persist(rec); err != nil {
			e.broken = true
		}
		signal(e.updates)
	}()
	res, result := e.adapter.Execute(ctx, c, in)
	if result.code != "" || res == nil {
		if result.code != "" {
			f = result
		}
		if f.code != "networkError" && f.code != "incompleteResponse" && f.code != "upstreamError" {
			outcome = "failed"
		}
		reject(w, f, v.Phase)
		return
	}
	defer res.Body.Close()
	typ, _, _ := mime.ParseMediaType(res.Header.Get("Content-Type"))
	w.Header().Set("Cache-Control", "no-store")
	if res.StatusCode != 200 {
		f = failure{"upstreamError", 502, 0}
		reject(w, f, v.Phase)
		return
	}
	f = failure{"incompleteResponse", 502, 0}
	if meta.Stream && typ == "text/event-stream" {
		started := false
		usage, err = p.RelaySSE(in.Operation, res.Body, func(frame []byte) error {
			if !started {
				v.Phase = "streaming"
				if err := e.mark(v, a.Ref); err != nil {
					return err
				}
				w.Header().Set("Content-Type", "text/event-stream")
				w.Header().Set("X-Accel-Buffering", "no")
				started = true
			}
			if _, err := w.Write(frame); err != nil {
				return err
			}
			return controller.Flush()
		})
		if err != nil {
			if !started {
				reject(w, f, v.Phase)
			} else if ctx.Err() == nil {
				panic(http.ErrAbortHandler)
			}
			return
		}
	} else if !meta.Stream && typ == "application/json" {
		data, err := io.ReadAll(io.LimitReader(res.Body, p.MaxResponseBytes+1))
		if err == nil {
			usage, err = p.ParseResponse(in.Operation, data)
		}
		if err != nil {
			reject(w, f, v.Phase)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		if _, err = w.Write(data); err != nil {
			return
		}
	} else {
		reject(w, f, v.Phase)
		return
	}
	f = failure{}
	outcome = "succeeded"
	v.Phase = "finished"
}
