package center

import (
	"database/sql"
	"encoding/json"

	"math/big"
	"net/http"

	"time"
)

var Version = "dev"

func (s *server) sampleBalance(tx *sql.Tx, now time.Time) error {
	pol, err := readPolicy(tx)
	if err != nil {
		return err
	}
	list, err := s.inventory(tx, pol, now, "")
	if err != nil {
		return err
	}
	var sum big.Rat
	unknown := 0
	var v *string
	for _, a := range list {
		if a.AvailableCredits == nil || (a.Availability != "ready" && a.Availability != "busy" && a.Availability != "exhausted") {
			unknown++
			continue
		}
		sum.Add(&sum, &a.balance)
		val := amount(&sum)
		v = &val
	}
	if _, err = tx.Exec(`DELETE FROM balance_history WHERE at<?`, now.Add(-8*24*time.Hour).UnixMilli()); err != nil {
		return err
	}
	_, err = tx.Exec(`INSERT OR REPLACE INTO balance_history VALUES(?,?,?)`, now.Truncate(time.Minute).UnixMilli(), v, unknown)
	return err
}
func (s *server) trend(w http.ResponseWriter, r *http.Request) {
	now := time.Now().UTC()
	step := time.Hour
	size := 24
	if r.URL.Query().Get("range") == "7d" {
		step = 6 * time.Hour
		size = 28
	}
	type point struct {
		At      time.Time `json:"at"`
		Balance *string   `json:"balance"`
		Unknown int       `json:"unknown"`
		Cost    *string   `json:"cost"`
		sum     big.Rat
	}
	points := make([]point, size)
	start := now.Truncate(step).Add(-step * time.Duration(size-1))
	for i := range points {
		points[i].At = start.Add(step * time.Duration(i))
	}
	rows, err := s.db.Query(`SELECT at,balance,unknown FROM balance_history WHERE at BETWEEN ? AND ? ORDER BY at`, start.UnixMilli(), now.UnixMilli())
	if err != nil {
		report(w, err)
		return
	}
	defer rows.Close()
	for rows.Next() {
		var at int64
		var v *string
		var u int
		if err = rows.Scan(&at, &v, &u); err != nil {
			report(w, err)
			return
		}
		p := &points[(at-start.UnixMilli())/step.Milliseconds()]
		p.Balance = v
		p.Unknown = u
	}
	if err = rows.Err(); err != nil {
		report(w, err)
		return
	}
	rows.Close()
	rows, err = s.db.Query(`SELECT (created-?)/?,credits,count(*) FROM executions WHERE created BETWEEN ? AND ? AND conflict=0 AND settlement='confirmed' GROUP BY 1,credits`, start.UnixMilli(), step.Milliseconds(), start.UnixMilli(), now.UnixMilli())
	if err != nil {
		report(w, err)
		return
	}
	defer rows.Close()
	for rows.Next() {
		var i int
		var credits string
		var n int64
		if err = rows.Scan(&i, &credits, &n); err != nil {
			report(w, err)
			return
		}
		var v big.Rat
		if addAmount(&v, credits) {
			p := &points[i]
			p.sum.Add(&p.sum, v.Mul(&v, big.NewRat(n, 1)))
			a := amount(&p.sum)
			p.Cost = &a
		}
	}
	if err = rows.Err(); err != nil {
		report(w, err)
		return
	}
	rows.Close()
	rows, err = s.db.Query(`SELECT model,node,account,receipt FROM executions WHERE created BETWEEN ? AND ? AND conflict=0 AND json_extract(receipt,'$.errorCode') IN ('upstreamQueued','modelLimited') ORDER BY created DESC`, now.Add(-48*time.Hour).UnixMilli(), now.UnixMilli())
	if err != nil {
		report(w, err)
		return
	}
	defer rows.Close()
	limits := []any{}
	seen := map[[3]string]bool{}
	for rows.Next() {
		var m, n, a, raw string
		var rec struct {
			FinishedAt        time.Time
			RetryAfterSeconds int
		}
		if err = rows.Scan(&m, &n, &a, &raw); err != nil {
			report(w, err)
			return
		}
		key := [3]string{m, n, a}
		if seen[key] || json.Unmarshal([]byte(raw), &rec) != nil || rec.RetryAfterSeconds < 1 || rec.RetryAfterSeconds > 86400 {
			continue
		}
		until := rec.FinishedAt.Add(time.Duration(rec.RetryAfterSeconds) * time.Second)
		if until.After(now) {
			seen[key] = true
			limits = append(limits, map[string]any{"model": m, "nodeId": n, "accountRef": a, "until": until})
		}
	}
	if err = rows.Err(); err != nil {
		report(w, err)
		return
	}
	respond(w, 200, map[string]any{"points": points, "limits": limits})
}
