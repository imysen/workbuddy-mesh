package center

import (
	"context"
	"database/sql"
	"encoding/json"
	"io"
	"log"
	"net/http"
	"slices"
	"time"

	p "workbuddymesh/internal/protocol"
)

type checkinPlan struct {
	Enabled bool  `json:"enabled"`
	Login   bool  `json:"login"`
	Hours   []int `json:"hours"`
}

func readCheckinPlan(db queryer) (checkinPlan, error) {
	var plan checkinPlan
	var hours string
	err := db.QueryRow("SELECT enabled,login,hours FROM checkin_plan WHERE id=1").Scan(&plan.Enabled, &plan.Login, &hours)
	if err == nil {
		err = json.Unmarshal([]byte(hours), &plan.Hours)
	}
	return plan, err
}
func (s *server) putCheckinPlan(w http.ResponseWriter, r *http.Request) {
	var plan checkinPlan
	if !decode(w, r, &plan) {
		return
	}
	slices.Sort(plan.Hours)
	if len(plan.Hours) == 0 || len(plan.Hours) > 24 || plan.Hours[0] < 0 || plan.Hours[len(plan.Hours)-1] > 23 || len(slices.Compact(plan.Hours)) != len(plan.Hours) {
		report(w, invalid("请选择 0 至 23 点之间不重复的签到时间。"))
		return
	}
	if s.manage(w, r, "checkin.plan", "", func(tx *sql.Tx) error {
		if _, err := tx.Exec("UPDATE checkin_plan SET enabled=?,login=?,hours=? WHERE id=1", plan.Enabled, plan.Login, jsonText(plan.Hours)); err != nil {
			return err
		}
		_, err := tx.Exec(`UPDATE checkins SET state='cancelled' WHERE state='pending' AND
        ((source='scheduled' AND NOT ?) OR (source='login' AND NOT ?))`, plan.Enabled, plan.Login)
		return err
	}) {
		respond(w, 200, plan)
	}
}

type checkinEntry struct {
	Ref    string     `json:"accountRef"`
	Source string     `json:"source"`
	State  string     `json:"state"`
	At     time.Time  `json:"at"`
	Due    *time.Time `json:"due,omitempty"`
	Verify bool       `json:"verify,omitempty"`
}

func readCheckins(db queryer, query string, args ...any) ([]checkinEntry, error) {
	rows, err := db.Query("SELECT ref,source,state,at,due,verify FROM checkins "+query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []checkinEntry{}
	for rows.Next() {
		var e checkinEntry
		var at, due int64
		if err := rows.Scan(&e.Ref, &e.Source, &e.State, &at, &due, &e.Verify); err != nil {
			return nil, err
		}
		e.At = utc(at)
		if due > at && (e.State == "limited" || e.State == "pending") {
			d := utc(due)
			e.Due = &d
		}
		out = append(out, e)
	}
	return out, rows.Err()
}
func todayCheckins(db queryer, list []accountView, now time.Time) error {
	rows, err := readCheckins(db, "WHERE id IN (SELECT max(id) FROM checkins WHERE day=? GROUP BY ref)", p.CheckinDay(now))
	if err != nil {
		return err
	}
	byRef := map[string]*checkinEntry{}
	for i := range rows {
		byRef[rows[i].Ref] = &rows[i]
	}
	for i := range list {
		list[i].Checkin = byRef[list[i].Account.AccountRef]
	}
	return nil
}
func (s *server) getCheckins(w http.ResponseWriter, r *http.Request) {
	plan, err := readCheckinPlan(s.db)
	if err != nil {
		report(w, err)
		return
	}
	ref := r.URL.Query().Get("accountRef")
	logs, err := readCheckins(s.db, "WHERE (?='' OR ref=?) ORDER BY id DESC LIMIT 200", ref, ref)
	if err != nil {
		report(w, err)
		return
	}
	respond(w, 200, map[string]any{"plan": plan, "logs": logs})
}

func eligibleCheckin(a accountView) bool {
	if !a.Enabled || a.busy > 0 {
		return false
	}
	switch a.Availability {
	case "ready", "unknown_quota", "no_model", "exhausted":
		return true
	}
	return false
}

// Queue in the same transaction as the first ownership claim. Polling and
// renewing a lease never generate another task.
func queueLoginCheckin(tx *sql.Tx, ref string, now time.Time) error {
	plan, err := readCheckinPlan(tx)
	if err != nil || !plan.Login {
		return err
	}
	_, err = queueCheckin(tx, ref, "login", now, now, 0, false)
	return err
}

func queueCheckin(tx *sql.Tx, ref, source string, now, due time.Time, attempt int, verify bool) (bool, error) {
	day := p.CheckinDay(now)
	if p.CheckinDay(due) != day {
		return false, nil
	}
	res, err := tx.Exec(`INSERT INTO checkins(day,ref,source,state,at,due,attempt,verify)
        SELECT ?,?,?,'pending',?,?,?,? WHERE NOT EXISTS (
          SELECT 1 FROM checkins WHERE ref=? AND state='limited' AND due>?
        ) ON CONFLICT DO NOTHING`, day, ref, source, now.UnixMilli(), due.UnixMilli(), attempt, verify, ref, now.UnixMilli())
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n == 1, err
}

// A failed authorization or explicit refusal must not turn into periodic retries.
func mayQueue(a accountView, source string, slot time.Time) bool {
	if !eligibleCheckin(a) {
		return false
	}
	last := a.Checkin
	if last == nil {
		return true
	}
	switch last.State {
	case "pending", "running", "already", "success", "restricted", "unsupported", "inactive":
		return false
	case "auth", "denied", "limited", "failed", "unknown", "upgrade":
		return source == "manual"
	}
	return source == "manual" || last.At.Before(slot)
}
func (s *server) enqueue(tx *sql.Tx, now time.Time, refs map[string]bool) (int, error) {
	source := "manual"
	slot := now
	if refs == nil {
		source = "scheduled"
		plan, err := readCheckinPlan(tx)
		if err != nil || !plan.Enabled {
			return 0, err
		}
		local := now.In(beijingTime)
		hour := -1
		for _, h := range plan.Hours {
			if h <= local.Hour() {
				hour = h
			}
		}
		if hour < 0 {
			return 0, nil
		}
		slot = time.Date(local.Year(), local.Month(), local.Day(), hour, 0, 0, 0, beijingTime)
	}
	pol, err := readPolicy(tx)
	if err != nil {
		return 0, err
	}
	list, err := s.inventory(tx, pol, now, "")
	if err != nil {
		return 0, err
	}
	if err = todayCheckins(tx, list, now); err != nil {
		return 0, err
	}
	count := 0
	for _, a := range list {
		ref := a.Account.AccountRef
		if refs != nil && !refs[ref] || !mayQueue(a, source, slot) {
			continue
		}
		verify := a.Checkin != nil && a.Checkin.State == "unknown"
		added, err := queueCheckin(tx, ref, source, now, now, 0, verify)
		if err != nil {
			return 0, err
		}
		if added {
			count++
		}
	}
	return count, nil
}

func (s *server) manualCheckins(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Refs []string `json:"accountRefs"`
	}
	if !decodeLimited(w, r, &req, 128<<10) {
		return
	}
	refs := map[string]bool{}
	for _, ref := range req.Refs {
		if !p.ValidID(ref) {
			report(w, invalid("无效的账号标识。"))
			return
		}
		refs[ref] = true
	}
	if len(refs) == 0 {
		report(w, invalid("请选择账号。"))
		return
	}
	var count int
	if !s.manage(w, r, "checkin.manual", "", func(tx *sql.Tx) error {
		var err error
		count, err = s.enqueue(tx, time.Now(), refs)
		return err
	}) {
		return
	}
	if count > 0 {
		select {
		case s.checkinWake <- struct{}{}:
		default:
		}
	}
	respond(w, 202, map[string]int{"queued": count, "skipped": len(refs) - count})
}

func (s *server) checkinLoop(ctx context.Context) {
	tick := time.NewTicker(5 * time.Second)
	defer tick.Stop()
	var next time.Time
	for ctx.Err() == nil {
		now := time.Now()
		schedule := !now.Before(next)
		if schedule {
			next = now.Add(time.Minute)
		}
		if err := s.processCheckins(ctx, now, schedule, s.sendCheckin); err != nil && ctx.Err() == nil {
			log.Printf("签到任务处理失败: %T", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		case <-s.checkinWake:
		}
	}
}

type checkinJob struct {
	id          int64
	ref, source string
	verify      bool
	attempt     int
	at          int64
}
type checkinSend func(context.Context, accountView, p.CheckinRequest) p.CheckinResult

func (s *server) processCheckins(ctx context.Context, now time.Time, schedule bool, send checkinSend) error {
	day := p.CheckinDay(now)
	if schedule {
		tx, err := s.db.BeginTx(ctx, nil)
		if err != nil {
			return err
		}
		defer tx.Rollback()
		if _, err = tx.Exec(`UPDATE checkins SET state=CASE WHEN state='running' THEN 'unknown' ELSE 'cancelled' END WHERE state IN ('pending','running') AND day<?`, day); err != nil {
			return err
		}
		// A crash between sending the request and storing its result requires read-only reconciliation.
		if _, err = tx.Exec(`UPDATE checkins SET state='pending',verify=1 WHERE state='running' AND day=? AND at<?`, day, now.Add(-time.Minute).UnixMilli()); err != nil {
			return err
		}
		if _, err = s.enqueue(tx, now, nil); err != nil {
			return err
		}
		if err = tx.Commit(); err != nil {
			return err
		}
	}
	rows, err := s.db.QueryContext(ctx, `SELECT id,ref,source,verify,attempt,at FROM checkins WHERE state='pending' AND day=? AND due<=? ORDER BY due,id LIMIT 20`, day, now.UnixMilli())
	if err != nil {
		return err
	}
	defer rows.Close()
	var jobs []checkinJob
	for rows.Next() {
		var j checkinJob
		if err = rows.Scan(&j.id, &j.ref, &j.source, &j.verify, &j.attempt, &j.at); err != nil {
			return err
		}
		jobs = append(jobs, j)
	}
	if err = rows.Err(); err != nil || len(jobs) == 0 {
		return err
	}
	for _, j := range jobs {
		if ctx.Err() != nil || p.CheckinDay(time.Now()) != day {
			return ctx.Err()
		}
		if err = s.dispatchCheckin(ctx, j, day, send); err != nil {
			return err
		}
	}
	return nil
}

func (s *server) dispatchCheckin(ctx context.Context, j checkinJob, day string, send checkinSend) error {
	now := time.Now()
	pol, err := readPolicy(s.db)
	if err != nil {
		return err
	}
	list, err := s.inventory(s.db, pol, now, "")
	if err != nil {
		return err
	}
	var account accountView
	for _, a := range list {
		if a.Account.AccountRef == j.ref {
			account = a
			break
		}
	}
	if !eligibleCheckin(account) {
		switch account.Availability {
		case "busy", "stale", "offline", "lease_expired", "draining", "unavailable", "queued":
			if now.Sub(utc(j.at)) < 5*time.Minute {
				_, err = s.db.Exec("UPDATE checkins SET due=? WHERE id=? AND state='pending'", now.Add(10*time.Second).UnixMilli(), j.id)
				return err
			}
		}
		_, err = s.db.Exec("UPDATE checkins SET state='skipped' WHERE id=? AND state='pending'", j.id)
		return err
	}
	res, err := s.db.Exec(`UPDATE checkins SET state='running',at=? WHERE id=? AND state='pending'
      AND EXISTS (SELECT 1 FROM accounts a JOIN nodes n ON n.id=a.node WHERE a.ref=? AND a.enabled AND n.enabled AND a.blocked='' AND a.epoch=? AND a.owner=?)`, now.UnixMilli(), j.id, j.ref, account.epoch, account.Account.OwnerEpoch)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return nil
	}
	req := p.CheckinRequest{Target: p.CatalogRequest{AccountRef: j.ref, Epoch: account.epoch, OwnerEpoch: account.Account.OwnerEpoch}, Day: day, Verify: j.verify}
	result := send(ctx, account, req)
	now = time.Now()
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	plan, err := readCheckinPlan(tx)
	if err != nil {
		return err
	}
	enabled := j.source == "manual" || j.source == "login" && plan.Login || j.source == "scheduled" && plan.Enabled
	if enabled && result.State == "busy" && now.Sub(utc(j.at)) < 2*time.Minute && j.attempt < 2 {
		_, err = tx.Exec("UPDATE checkins SET state='pending',attempt=attempt+1,due=? WHERE id=?", now.Add(15*time.Second).UnixMilli(), j.id)
		if err != nil {
			return err
		}
		return tx.Commit()
	}
	due := now
	if result.State == "limited" {
		due = now.Add(time.Duration(max(result.RetryAfter, 1)) * time.Second)
	}
	if _, err = tx.Exec("UPDATE checkins SET state=?,at=?,due=? WHERE id=?", result.State, now.UnixMilli(), due.UnixMilli(), j.id); err != nil {
		return err
	}
	if enabled && p.CheckinDay(now) == day {
		switch {
		case result.State == "unknown" && !j.verify:
			_, err = queueCheckin(tx, j.ref, j.source, now, now.Add(time.Duration(max(30, result.RetryAfter))*time.Second), j.attempt, true)
		case result.State == "temporary" && j.attempt < 2 && !j.verify:
			delay := []int{600, 1800}[j.attempt]
			_, err = queueCheckin(tx, j.ref, j.source, now, now.Add(time.Duration(max(delay, result.RetryAfter))*time.Second), j.attempt+1, false)
		}
	}
	if err != nil {
		return err
	}
	return tx.Commit()
}

func (s *server) sendCheckin(ctx context.Context, a accountView, req p.CheckinRequest) p.CheckinResult {
	ctx, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	res, err := s.call(ctx, node{ID: a.NodeID, IP: a.ip, Pin: a.pin}, "accounts/checkin", req)
	if err == nil {
		defer res.Body.Close()
		switch res.StatusCode {
		case 404, 405:
			return p.CheckinResult{State: "upgrade"}
		case 409:
			return p.CheckinResult{State: "busy"}
		case 200:
			b, err := io.ReadAll(io.LimitReader(res.Body, 4097))
			var result p.CheckinResult
			if err == nil && len(b) <= 4096 && p.Decode(b, &result) == nil {
				return result
			}
		}
	}
	return p.CheckinResult{State: "unknown"}
}
