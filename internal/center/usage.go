package center

import (
	"net/http"
	"strings"
	"time"
)

type usageCount struct {
	Requests   int     `json:"requests"`
	Successful int     `json:"successful"`
	Failed     int     `json:"failed"`
	Input      int64   `json:"input"`
	Output     int64   `json:"output"`
	Missing    int     `json:"missing"`
	Credits    float64 `json:"credits"`
	Pending    int     `json:"pending"`
	Cost       float64 `json:"cost"`
	Priced     int     `json:"priced"`
}

func (c *usageCount) add(v usageCount) {
	c.Requests += v.Requests
	c.Successful += v.Successful
	c.Failed += v.Failed
	c.Input += v.Input
	c.Output += v.Output
	c.Missing += v.Missing
	c.Credits += v.Credits
	c.Pending += v.Pending
	c.Cost += v.Cost
	c.Priced += v.Priced
}

type usageDetail struct {
	Name   string `json:"name"`
	Detail string `json:"detail"`
	usageCount
}
type usageRows map[string]*usageDetail

func (rows usageRows) add(id, name, detail string, v usageCount) {
	if rows[id] == nil {
		rows[id] = &usageDetail{Name: name, Detail: detail}
	}
	rows[id].add(v)
}

// Only the retained detail period can be broken down by account, key or day.
// Return aggregates, never send the browser individual receipts or key material.
func (s *server) usage(w http.ResponseWriter, r *http.Request) {
	now := time.Now().In(beijingTime)
	today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, beijingTime)
	monday := today.AddDate(0, 0, -(int(today.Weekday())+6)%7)
	start, end := today, today
	q := r.URL.Query()
	if q.Has("start") || q.Has("end") {
		var e1, e2 error
		start, e1 = time.ParseInLocation(time.DateOnly, q.Get("start"), beijingTime)
		end, e2 = time.ParseInLocation(time.DateOnly, q.Get("end"), beijingTime)
		if e1 != nil || e2 != nil || end.Before(start) || end.After(today) || start.Before(today.AddDate(0, 0, -89)) {
			report(w, invalid("请选择最近 90 天内的有效日期范围（北京时间）"))
			return
		}
	}
	since, until := start.UnixMilli(), end.AddDate(0, 0, 1).UnixMilli()
	hourly := start.Equal(end)
	rows, err := s.db.QueryContext(r.Context(), `WITH data AS (
 SELECT e.created,e.key_id,coalesce(k.name,e.key_id) key_name,e.node,e.account,coalesce(nullif(json_extract(a.info,'$.nickname'),''),nullif(l.label,''),e.account) label,e.model,
 CASE WHEN NOT e.conflict THEN json_extract(e.receipt,'$.outcome') END outcome,
 CASE WHEN NOT e.conflict THEN e.input_tokens END i, CASE WHEN NOT e.conflict THEN e.output_tokens END o,
 coalesce(json_extract(e.receipt,'$.usage.cachedTokens'),0) cached,
 CASE WHEN e.conflict=0 AND e.settlement='confirmed' THEN cast(e.credits AS REAL) ELSE 0 END credit,
 e.conflict OR e.settlement='pending' pending,p.hit,p.miss,p.output
 FROM executions e LEFT JOIN execution_prices p ON p.id=e.id LEFT JOIN api_keys k ON k.id=e.key_id LEFT JOIN account_labels l ON l.ref=e.account LEFT JOIN accounts a ON a.ref=e.account
 WHERE e.created>=? AND e.created<?)
 SELECT (created/3600000)*3600000,key_id,key_name,node,account,label,model,count(*),coalesce(sum(outcome='succeeded'),0),coalesce(sum(outcome IN ('failed','rejected')),0),coalesce(sum(i),0),coalesce(sum(o),0),sum(i IS NULL OR o IS NULL),sum(credit),sum(pending),
 coalesce(sum((cached*hit+(i-cached)*miss+o*output)/1000000.0),0),count(i+o+hit+miss+output)
 FROM data GROUP BY 1,2,4,5,7`, min(monday.UnixMilli(), since), today.AddDate(0, 0, 1).UnixMilli())
	if err != nil {
		report(w, err)
		return
	}
	defer rows.Close()
	var day, week, period usageCount
	buckets, models, keys, nodes, accounts, pairs := usageRows{}, usageRows{}, usageRows{}, usageRows{}, usageRows{}, usageRows{}
	layout := time.DateOnly
	if hourly {
		layout = "15:04"
	}
	for rows.Next() {
		var v usageCount
		var at int64
		var id, key, node, account, name, model string
		if err = rows.Scan(&at, &id, &key, &node, &account, &name, &model, &v.Requests, &v.Successful, &v.Failed, &v.Input, &v.Output, &v.Missing, &v.Credits, &v.Pending, &v.Cost, &v.Priced); err != nil {
			report(w, err)
			return
		}
		if at >= today.UnixMilli() {
			day.add(v)
		}
		if at >= monday.UnixMilli() {
			week.add(v)
		}
		if at < since || at >= until {
			continue
		}
		period.add(v)
		model = strings.TrimPrefix(model, "cn:")
		t := time.UnixMilli(at).In(beijingTime)
		bucket := t.Format(layout)
		date := t.Format(time.DateOnly)
		buckets.add(bucket, bucket, "", v)
		models.add(model, model, "", v)
		keys.add(id, key, id, v)
		nodes.add(node, node, "", v)
		accounts.add(date+"/"+account, name, date, v)
		pairs.add(account+"/"+model, name, model, v)
	}
	if err = rows.Err(); err != nil {
		report(w, err)
		return
	}
	respond(w, 200, map[string]any{"today": day, "week": week, "period": period, "buckets": buckets, "models": models, "keys": keys, "nodes": nodes, "accounts": accounts, "pairs": pairs})
}
