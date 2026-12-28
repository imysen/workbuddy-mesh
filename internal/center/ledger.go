package center

import (
	"context"
	"database/sql"
	"encoding/json"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"
	p "workbuddymesh/internal/protocol"
)

type evidence struct {
	Ref     string `json:"evidenceRef"`
	Credits string `json:"credits"`
}
type execution struct {
	Estimate     *float64            `json:"estimatedCny,omitempty"`
	KeyID        string              `json:"keyId"`
	KeyName      string              `json:"keyName"`
	KeyPrefix    string              `json:"keyPrefix"`
	ID           string              `json:"executionId"`
	Request      string              `json:"requestId"`
	Node         string              `json:"nodeId"`
	Epoch        int64               `json:"epoch"`
	Account      string              `json:"accountRef"`
	Owner        int64               `json:"ownerEpoch"`
	Model        string              `json:"model"`
	Created      time.Time           `json:"createdAt"`
	Deadline     time.Time           `json:"deadline"`
	State        string              `json:"state"`
	Released     *time.Time          `json:"slotReleasedAt"`
	Settlement   string              `json:"settlement"`
	Receipt      *p.ExecutionReceipt `json:"receipt"`
	Supplement   *evidence           `json:"supplement,omitempty"`
	Supplemented *time.Time          `json:"supplementedAt,omitempty"`
	Conflict     bool                `json:"conflict"`
}

func (s *server) executions(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	settlement, request := q.Get("settlement"), q.Get("requestId")
	limit, cursor := 50, int64(0)
	var err error
	if q.Has("limit") {
		limit, err = strconv.Atoi(q.Get("limit"))
	}
	if err == nil && q.Has("cursor") {
		cursor, err = strconv.ParseInt(q.Get("cursor"), 10, 64)
	}
	if err != nil || limit < 1 || limit > 200 || cursor < 0 || request != "" && !p.ValidID(request) || settlement != "" && settlement != "pending" && settlement != "confirmed" && settlement != "no_charge" {
		report(w, invalid("查询参数无效"))
		return
	}
	// Only fixed predicates enter the SQL. Keep optional clauses separate so SQLite
	// can use log_key, log_model and log_time for selective queries.
	const selectLogs = `SELECT e.rowid,e.key_id,coalesce(k.name,''),coalesce(k.prefix,''),e.id,e.request,e.node,e.epoch,e.account,e.owner,e.model,e.created,e.deadline,e.state,e.released,e.settlement,e.receipt,e.evidence,e.credits,e.supplemented,e.conflict,pr.hit,pr.miss,pr.output FROM executions e LEFT JOIN execution_prices pr ON pr.id=e.id LEFT JOIN api_keys k ON k.id=e.key_id WHERE 1=1`
	clauses := []string{selectLogs}
	args := []any{}
	for _, f := range []struct{ key, predicate string }{
		{"settlement", "AND e.settlement=?"}, {"requestId", "AND e.request=?"},
		{"keyId", "AND e.key_id=?"}, {"nodeId", "AND e.node=?"},
	} {
		if v := q.Get(f.key); v != "" {
			clauses = append(clauses, f.predicate)
			args = append(args, v)
		}
	}
	if v := strings.TrimPrefix(q.Get("model"), "cn:"); v != "" {
		clauses = append(clauses, `AND e.model IN (?,?)`)
		args = append(args, v, "cn:"+v)
	}
	if v := q.Get("accountRef"); v != "" {
		clauses = append(clauses, `AND (e.account=? OR json_extract(e.receipt,'$.actualAccountRef')=?)`)
		args = append(args, v, v)
	}
	var start time.Time
	for _, x := range []struct{ name, predicate string }{{"from", "AND e.created>=?"}, {"to", "AND e.created<?"}} {
		if v := q.Get(x.name); v != "" {
			t, err := time.Parse(time.RFC3339, v)
			if err != nil || (!start.IsZero() && !t.After(start)) {
				report(w, invalid("时间范围无效"))
				return
			}
			start = t
			clauses = append(clauses, x.predicate)
			args = append(args, t.UnixMilli())
		}
	}
	if cursor > 0 {
		clauses = append(clauses, "AND e.rowid<?")
		args = append(args, cursor)
	}
	clauses = append(clauses, "ORDER BY e.rowid DESC LIMIT ?")
	rows, err := s.db.QueryContext(r.Context(), strings.Join(clauses, " "), append(args, limit+1)...)
	if err != nil {
		report(w, err)
		return
	}
	defer rows.Close()
	items := []execution{}
	var next *string
	var rowid int64
	for rows.Next() {
		if len(items) == limit {
			c := strconv.FormatInt(rowid, 10)
			next = &c
			break
		}
		var v execution
		var created, deadline int64
		var released, supplemented *int64
		var receipt, ref, credits *string
		var hit, miss, out *float64
		if err = rows.Scan(&rowid, &v.KeyID, &v.KeyName, &v.KeyPrefix, &v.ID, &v.Request, &v.Node, &v.Epoch, &v.Account, &v.Owner, &v.Model, &created, &deadline, &v.State, &released, &v.Settlement, &receipt, &ref, &credits, &supplemented, &v.Conflict, &hit, &miss, &out); err != nil {
			report(w, err)
			return
		}
		v.Created = utc(created)
		v.Deadline = utc(deadline)
		if released != nil {
			t := utc(*released)
			v.Released = &t
		}
		if receipt != nil {
			if err = json.Unmarshal([]byte(*receipt), &v.Receipt); err != nil {
				report(w, err)
				return
			}
		}
		if hit != nil && miss != nil && out != nil && v.Receipt != nil && !v.Conflict {
			v.Estimate = (rate{*hit, *miss, *out}).estimate(v.Receipt.Usage)
		}
		if ref != nil && credits != nil && supplemented != nil {
			v.Supplement = &evidence{*ref, *credits}
			t := utc(*supplemented)
			v.Supplemented = &t
		}
		items = append(items, v)
	}
	if err = rows.Err(); err != nil {
		report(w, err)
		return
	}
	rows.Close()
	respond(w, 200, map[string]any{"items": items, "nextCursor": next})
}
func (s *server) settle(w http.ResponseWriter, r *http.Request) {
	var in evidence
	if !decode(w, r, &in) {
		return
	}
	if !p.ValidID(in.Ref) || !p.ValidCredits(in.Credits) {
		report(w, invalid("请提供有效的逐笔凭证引用和非负积分"))
		return
	}
	if s.manage(w, r, "execution.settle", "", func(tx *sql.Tx) error {
		var saved, ref, credits *string
		var status string
		var bad bool
		id := r.PathValue("id")
		if err := tx.QueryRow(`SELECT receipt,evidence,credits,settlement,conflict FROM executions WHERE id=?`, id).Scan(&saved, &ref, &credits, &status, &bad); err != nil {
			return err
		}
		if bad || saved == nil {
			return conflict("缺少有效的终态回执")
		}
		if ref != nil && *ref == in.Ref && credits != nil && *credits == in.Credits {
			return nil
		}
		var receipt p.ExecutionReceipt
		if status != "pending" || ref != nil || p.Decode([]byte(*saved), &receipt) != nil || receipt.ActualAccountRef == nil || *receipt.ActualAccountRef != receipt.AccountRef || receipt.Outcome == "unknown" || receipt.Usage != nil && receipt.Usage.Credits != nil {
			return conflict("仅允许为归属明确、费用未知的终态回执补录一次")
		}
		result, err := tx.Exec(`UPDATE OR IGNORE executions SET settlement='confirmed',evidence=?,credits=?,supplemented=? WHERE id=?`, in.Ref, in.Credits, time.Now().UnixMilli(), id)
		if err != nil {
			return err
		}
		if n, _ := result.RowsAffected(); n != 1 {
			return conflict("该凭证已使用")
		}
		return nil
	}) {
		w.WriteHeader(204)
	}
}
func (s *server) receipt(w http.ResponseWriter, r *http.Request) {
	var receipt p.ExecutionReceipt
	if !readInternal(w, r, &receipt) {
		return
	}
	var mismatch bool
	err := s.peerWrite(r, receipt.NodeID, false, func(tx *sql.Tx, _ bool) error { var err error; mismatch, err = applyReceipt(tx, receipt); return err })
	if err != nil {
		report(w, err)
		return
	}
	if mismatch {
		report(w, conflict("回执与派单不符，已隔离待核对"))
		return
	}
	w.WriteHeader(204)
}

// A conflict is a durable event, not a transaction failure. Preserve the first
// receipt and separate its accounting from the original slot reservation.
func applyReceipt(tx *sql.Tx, v p.ExecutionReceipt) (bool, error) {
	var old *string
	var account, req, sticky string
	var epoch, owner, created int64
	var ttl int
	var flagged bool
	err := tx.QueryRow(`SELECT account,request,epoch,owner,receipt,sticky_hash,sticky_ttl,created,conflict FROM executions WHERE id=? AND node=?`, v.ExecutionID, v.NodeID).Scan(&account, &req, &epoch, &owner, &old, &sticky, &ttl, &created, &flagged)
	if err != nil {
		return false, err
	}
	raw := jsonText(v)
	if flagged {
		return true, nil
	}
	if old != nil && *old == raw {
		return false, nil
	}
	wrong := v.ActualAccountRef != nil && *v.ActualAccountRef != account
	now := time.Now().UnixMilli()
	if wrong || old != nil || v.RequestID != req || v.AccountRef != account || epoch != v.Epoch || owner != v.OwnerEpoch {
		if wrong {
			if _, err = tx.Exec(`UPDATE nodes SET enabled=0 WHERE id=?`, v.NodeID); err != nil {
				return false, err
			}
		}
		if _, err = tx.Exec(`UPDATE executions SET conflict=1,receipt=coalesce(receipt,?),settlement='pending',state='unknown' WHERE id=?`, raw, v.ExecutionID); err != nil {
			return false, err
		}
		if _, err = tx.Exec(`DELETE FROM affinity WHERE account=?`, account); err != nil {
			return false, err
		}
		return true, record(tx, "receipt.conflict", v.NodeID, "failure")
	}
	var credits *string
	var input, output *int64
	state, settlement := "finished", "pending"
	if v.Outcome == "unknown" {
		state = "unknown"
	}
	if v.Outcome == "rejected" && v.Phase == "before_send" {
		settlement = "no_charge"
	}
	if v.Usage != nil {
		input, output = v.Usage.InputTokens, v.Usage.OutputTokens
		if v.ActualAccountRef != nil && v.Outcome != "unknown" && v.Usage.Credits != nil {
			credits = v.Usage.Credits
			settlement = "confirmed"
		}
	}
	if _, err = tx.Exec(`UPDATE executions SET state=?,settlement=?,receipt=?,input_tokens=?,output_tokens=?,credits=?,released=coalesce(released,?) WHERE id=?`, state, settlement, raw, input, output, credits, now, v.ExecutionID); err != nil {
		return false, err
	}
	if v.ErrorCode != nil && (*v.ErrorCode == "accountRestricted" || *v.ErrorCode == "authorizationExpired" || *v.ErrorCode == "sessionDead" || *v.ErrorCode == "credentialRevoked") {
		state := "expired"
		if *v.ErrorCode == "credentialRevoked" {
			state = "revoked"
		}
		if *v.ErrorCode == "sessionDead" {
			state = "session_dead"
		}
		if *v.ErrorCode == "accountRestricted" {
			state = "restricted"
		}
		if _, err = tx.Exec(`UPDATE accounts SET blocked=? WHERE ref=? AND owner=? AND blocked NOT IN ('restricted','removing')`, state, account, owner); err != nil {
			return false, err
		}
	}
	if sticky != "" && v.Outcome == "succeeded" && ttl > 0 && created+int64(ttl)*1000 > now {
		_, err = tx.Exec(`INSERT INTO affinity(hash,account,expires,created) SELECT ?,?,?,? WHERE EXISTS(SELECT 1 FROM accounts WHERE ref=? AND owner=? AND enabled=1 AND blocked='') ON CONFLICT(hash) DO UPDATE SET account=excluded.account,expires=excluded.expires,created=excluded.created WHERE affinity.created<excluded.created`, sticky, account, created+int64(ttl)*1000, created, account, owner)
	}
	return false, err
}
func (s *server) maintain() error {
	now := time.Now().UTC()
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	pol, err := readPolicy(tx)
	if err != nil {
		return err
	}
	res, err := tx.Exec(`UPDATE policy_options SET cleaned=? WHERE id=1 AND cleaned<=?`, now.Unix(), now.Unix()-int64(pol.Advanced.Cleanup))
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 1 {
		if _, err = tx.Exec(`DELETE FROM affinity WHERE expires<=?`, now.UnixMilli()); err != nil {
			return err
		}
	}
	for _, q := range []string{`DELETE FROM idempotency WHERE expires<=?`, `DELETE FROM auth_tasks WHERE expires+3600000<=?`, `UPDATE executions SET state='unknown',released=? WHERE released IS NULL AND deadline+5000<=?`} {
		args := []any{now.UnixMilli()}
		if q[0] == 'U' {
			args = append(args, now.UnixMilli())
		}
		if _, err = tx.Exec(q, args...); err != nil {
			return err
		}
	}
	// Preserve open, disputed and manually settled records. Times use different units.
	cutoff := now.AddDate(0, 0, -90)
	if _, err = tx.Exec(`DELETE FROM checkins WHERE day<?`, cutoff.In(beijingTime).Format(time.DateOnly)); err != nil {
		return err
	}
	// Group exact decimal amounts as text. Both statements use the same ordered
	// batch inside the same write transaction, so retries cannot count rows twice.
	const batch = `SELECT rowid FROM executions WHERE created<? AND released IS NOT NULL AND conflict=0 AND settlement!='pending' AND evidence IS NULL ORDER BY created,rowid LIMIT 500`
	const archiveSQL = `INSERT INTO archived_usage(bucket,requests,inputs,outputs)
 SELECT CASE WHEN settlement='confirmed' THEN credits ELSE '' END,count(*),sum(input_tokens),sum(output_tokens)
 FROM executions WHERE rowid IN (` + batch + `) GROUP BY 1
 ON CONFLICT(bucket) DO UPDATE SET requests=requests+excluded.requests,
 inputs=CASE WHEN inputs IS NOT NULL OR excluded.inputs IS NOT NULL THEN coalesce(inputs,0)+coalesce(excluded.inputs,0) END,
 outputs=CASE WHEN outputs IS NOT NULL OR excluded.outputs IS NOT NULL THEN coalesce(outputs,0)+coalesce(excluded.outputs,0) END`
	const deleteBatchSQL = `DELETE FROM executions WHERE rowid IN (` + batch + `)`
	if _, err = tx.Exec(archiveSQL, cutoff.UnixMilli()); err != nil {
		return err
	}
	if _, err = tx.Exec(deleteBatchSQL, cutoff.UnixMilli()); err != nil {
		return err
	}
	if _, err = tx.Exec(`DELETE FROM audit WHERE id IN (SELECT id FROM audit WHERE time<? ORDER BY time LIMIT 500)`, cutoff.Unix()); err != nil {
		return err
	}
	if err = s.sampleBalance(tx, now); err != nil {
		return err
	}
	return tx.Commit()
}

// A reservation expires if the Worker disappears, not because an answer
// takes a long time. Probe the original execution, never resend its payload.
func (s *server) watchExecution(ctx context.Context, cancel context.CancelCauseFunc, n node, id string, deadline time.Time) {
	timer := time.NewTimer(time.Until(deadline.Add(-time.Minute)))
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
		}
		if !deadline.After(time.Now()) {
			cancel(context.DeadlineExceeded)
			return
		}
		// Reconciliation may already have renewed this lease. If a status
		// check fails, retry during the remaining minute of the old lease.
		var until int64
		for attempt := 0; attempt < 2; attempt++ {
			err := s.db.QueryRowContext(ctx, "SELECT deadline FROM executions WHERE id=? AND released IS NULL AND receipt IS NULL", id).Scan(&until)
			if err == sql.ErrNoRows {
				return
			}
			if err == nil && until > deadline.UnixMilli() {
				deadline = time.UnixMilli(until)
				break
			}
			if attempt == 0 {
				s.recoverReceipt(ctx, n, id)
			}
		}
		left := time.Until(deadline)
		if left > time.Minute {
			timer.Reset(left - time.Minute)
		} else {
			timer.Reset(min(10*time.Second, left))
		}
	}
}

func (s *server) renewExecution(ctx context.Context, v p.ExecutionProgress, now time.Time) {
	if v.Phase != "sent" && v.Phase != "streaming" {
		return
	}
	_, _ = s.db.ExecContext(ctx, `UPDATE executions SET deadline=? WHERE id=? AND request=? AND node=? AND epoch=? AND account=? AND owner=?
		AND released IS NULL AND receipt IS NULL AND deadline>? AND deadline<=?`,
		now.Add(5*time.Minute).UnixMilli(), v.ExecutionID, v.RequestID, v.NodeID, v.Epoch, v.AccountRef, v.OwnerEpoch, now.UnixMilli(), now.Add(90*time.Second).UnixMilli())
}

// Reconciliation only queries the original execution. The worker also
// independently retries unacknowledged receipts across restarts.
func (s *server) reconcile(ctx context.Context) {
	tick := time.NewTicker(20 * time.Second)
	defer tick.Stop()
	var cursor int64
	for ctx.Err() == nil {
		rows, err := s.db.QueryContext(ctx, `SELECT e.rowid,e.id,n.id,n.ip,n.pin FROM executions e JOIN nodes n ON n.id=e.node WHERE e.receipt IS NULL AND e.conflict=0 AND e.created<? AND e.created>? AND n.seen>? AND e.rowid>? ORDER BY e.rowid LIMIT 20`, time.Now().Add(-10*time.Second).UnixMilli(), time.Now().Add(-24*time.Hour).UnixMilli(), time.Now().Unix()-50, cursor)
		if err == nil {
			type probe struct {
				n  node
				id string
			}
			var tasks []probe
			for rows.Next() {
				var q probe
				if rows.Scan(&cursor, &q.id, &q.n.ID, &q.n.IP, &q.n.Pin) == nil {
					tasks = append(tasks, q)
				}
			}
			rows.Close()
			if len(tasks) < 20 {
				cursor = 0
			}
			for _, q := range tasks {
				if ctx.Err() != nil {
					return
				}
				s.recoverReceipt(ctx, q.n, q.id)
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}
func (s *server) recoverReceipt(ctx context.Context, n node, id string) {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	res, err := s.call(ctx, n, "executions/"+id, nil)
	if err != nil {
		return
	}
	defer res.Body.Close()
	if res.StatusCode == http.StatusAccepted {
		data, err := io.ReadAll(io.LimitReader(res.Body, 32<<10))
		var progress p.ExecutionProgress
		if err == nil && p.Decode(data, &progress) == nil && progress.NodeID == n.ID && progress.ExecutionID == id {
			s.renewExecution(ctx, progress, time.Now())
		}
		return
	}
	if res.StatusCode != 200 {
		return
	}
	data, err := io.ReadAll(io.LimitReader(res.Body, 32<<10))
	var rec p.ExecutionReceipt
	if err != nil || p.Decode(data, &rec) != nil || rec.NodeID != n.ID || rec.ExecutionID != id {
		return
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return
	}
	defer tx.Rollback()
	if _, err = applyReceipt(tx, rec); err == nil {
		_ = tx.Commit()
	}
}
