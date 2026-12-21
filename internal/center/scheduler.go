package center

import (
	"encoding/json"
	"math/big"
	"net/http"
	"slices"
	"strings"
	"time"

	p "workbuddymesh/internal/protocol"
)

// Use exact decimal arithmetic for both account ranking and billing. Only
// decimal strings with at most 18 fractional places are accepted at ingress.
func amount(x *big.Rat) string {
	return strings.TrimSuffix(strings.TrimRight(x.FloatString(18), "0"), ".")
}
func addAmount(sum *big.Rat, v string) bool {
	if !decimal.MatchString(v) {
		return false
	}
	n, ok := new(big.Rat).SetString(v)
	if ok {
		sum.Add(sum, n)
	}
	return ok
}

type accountView struct {
	Label                    string     `json:"label"`
	NodeID                   string     `json:"nodeId"`
	Enabled                  bool       `json:"isEnabled"`
	GeneratedAt              time.Time  `json:"generatedAt"`
	Account                  p.Account  `json:"account"`
	Availability             string     `json:"availability"`
	AvailableCredits         *string    `json:"availableCredits"`
	NextExpiry               *time.Time `json:"nextExpiry"`
	epoch                    int64
	ip, pin                  string
	models                   []string
	balance, expiring        big.Rat
	busy, nodeBusy, capacity int
}

func (a *accountView) quota(now time.Time, pol policy) string {
	q := a.Account.QuotaObservedAt

	if q == nil || a.Account.Packages == nil || q.After(now.Add(5*time.Second)) {
		return "unknown_quota"
	}
	stale := now.Sub(*q) > time.Duration(pol.QuotaTTL)*time.Second
	unknown := false
	for _, batch := range a.Account.Packages {
		if batch.ExpiresAt != nil && !batch.ExpiresAt.After(now) {
			continue
		}
		if batch.RemainingCredits == nil {
			unknown = true
			continue
		}
		before := new(big.Rat).Set(&a.balance)
		if !addAmount(&a.balance, *batch.RemainingCredits) {
			unknown = true
			continue
		}
		if a.balance.Cmp(before) > 0 && batch.ExpiresAt != nil {
			if a.NextExpiry == nil || batch.ExpiresAt.Before(*a.NextExpiry) {
				a.NextExpiry = batch.ExpiresAt
				a.expiring.SetInt64(0)
			}
			if a.NextExpiry.Equal(*batch.ExpiresAt) {
				a.expiring.Add(&a.expiring, before.Sub(&a.balance, before))
			}
		}
	}
	if a.balance.Sign() == 0 && unknown {
		return "unknown_quota"
	}
	credits := amount(&a.balance)
	a.AvailableCredits = &credits
	if stale {
		return "unknown_quota"
	}
	if a.balance.Sign() == 0 {
		return "exhausted"
	}
	return "ready"
}

// Only the most recent full snapshot can make a worker schedulable. Local
// in-flight reservations and the worker's report overlap; take their maximum.
func (s *server) inventory(db queryer, pol policy, now time.Time, nodeFilter string) ([]accountView, error) {
	rows, err := db.Query(`WITH active AS (
  SELECT node,account,count(*) AS slots FROM executions WHERE released IS NULL AND deadline>? GROUP BY node,account
 ), loads AS (SELECT node,sum(slots) AS slots FROM active GROUP BY node)
 SELECT coalesce(labels.label,''),a.node,a.enabled,a.generated,a.info,a.epoch,a.lease,a.present,a.blocked,
  n.version,n.protocol,n.ip,n.pin,n.enabled,coalesce(n.seen,0),r.epoch,r.state,r.models,r.capacity,r.in_flight,
  coalesce(l.slots,0),coalesce(b.slots,0), EXISTS(SELECT 1 FROM clock_alerts WHERE node=a.node)
 FROM accounts a JOIN nodes n ON n.id=a.node JOIN runtime r ON r.node=a.node
 LEFT JOIN account_labels labels ON labels.ref=a.ref
 LEFT JOIN loads l ON l.node=a.node LEFT JOIN active b ON b.account=a.ref
 WHERE (?='' OR a.node=?) ORDER BY a.rowid`, now.UnixMilli(), nodeFilter, nodeFilter)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []accountView{}
	for rows.Next() {
		var a accountView
		var generated, lease, seen, epoch int64
		var present, enabled, skew bool
		var version, state, info, models, blocked string
		var reported, proto int
		if err = rows.Scan(&a.Label, &a.NodeID, &a.Enabled, &generated, &info, &a.epoch, &lease, &present, &blocked, &version, &proto, &a.ip, &a.pin, &enabled, &seen, &epoch, &state, &models, &a.capacity, &reported, &a.nodeBusy, &a.busy, &skew); err != nil {
			return nil, err
		}
		if err = json.Unmarshal([]byte(info), &a.Account); err != nil {
			return nil, err
		}
		var advertised []string
		if err = json.Unmarshal([]byte(models), &advertised); err != nil {
			return nil, err
		}
		for _, m := range a.Account.Models {
			if slices.Contains(advertised, m) && !a.Account.Limited[m].After(now) {
				a.models = append(a.models, m)
			}
		}
		a.GeneratedAt = utc(generated)
		a.busy = max(a.busy, a.Account.InFlight)
		a.nodeBusy = max(a.nodeBusy, reported)
		quota := a.quota(now, pol)
		switch {
		case blocked == "removing":
			a.Availability = "removing"
		case !a.Enabled || !enabled:
			a.Availability = "disabled"
		case skew:
			a.Availability = "clock_skew"
		case workerIssue(version, proto) != "":
			a.Availability = workerIssue(version, proto)
		case !s.allowed(a.ip) || a.pin == "" || now.Unix()-seen > 50 || seen > now.Unix()+1:
			a.Availability = "offline"
		case blocked != "":
			a.Availability = blocked
		case !present || epoch != a.epoch || a.GeneratedAt.After(now.Add(5*time.Second)) || now.Sub(a.GeneratedAt) > time.Duration(pol.SnapshotTTL)*time.Second:
			a.Availability = "stale"
		case lease <= now.Add(5*time.Second).UnixMilli():
			a.Availability = "lease_expired"
		case state != "ready":
			a.Availability = "draining"
		case a.Account.State != "ready" && a.Account.State != "busy":
			a.Availability = a.Account.State
		case quota != "ready":
			a.Availability = quota
		case len(a.models) == 0:
			a.Availability = "no_model"
		case a.Account.State == "busy" || a.busy >= a.Account.Capacity || a.nodeBusy >= a.capacity:
			a.Availability = "busy"
		default:
			a.Availability = "ready"
		}
		out = append(out, a)
	}
	return out, rows.Err()
}
func better(a, b *accountView, strategy string) bool {
	if strategy == "least_busy" {
		if a.busy != b.busy {
			return a.busy < b.busy
		}
		if a.nodeBusy != b.nodeBusy {
			return a.nodeBusy < b.nodeBusy
		}
	}
	if a.NextExpiry == nil && b.NextExpiry != nil {
		return false
	}
	if a.NextExpiry != nil && b.NextExpiry == nil {
		return true
	}
	if a.NextExpiry != nil && !a.NextExpiry.Equal(*b.NextExpiry) {
		return a.NextExpiry.Before(*b.NextExpiry)
	}
	if a.NextExpiry != nil {
		if cmp := a.expiring.Cmp(&b.expiring); cmp != 0 {
			return cmp > 0
		}
	} else if cmp := a.balance.Cmp(&b.balance); cmp != 0 {
		return cmp > 0
	}
	if a.busy != b.busy {
		return a.busy < b.busy
	}
	return a.Account.AccountRef < b.Account.AccountRef
}
func choose(rows []accountView, model, sticky, strategy string) (*accountView, bool) {
	var best *accountView
	busy := false
	for i := range rows {
		a := &rows[i]
		if !slices.Contains(a.models, model) {
			continue
		}
		if a.Availability != "ready" {
			busy = busy || a.Availability == "busy" || a.Availability == "queued"
			continue
		}
		if a.Account.AccountRef == sticky {
			return a, busy
		}
		if best == nil || better(a, best, strategy) {
			best = a
		}
	}
	return best, busy
}
func modelList(rows []accountView, allowed []string) []string {
	models := []string{}
	for _, a := range rows {
		if a.Availability != "ready" && a.Availability != "busy" && a.Availability != "unknown_quota" {
			continue
		}
		for _, m := range a.models {
			if (allowed == nil || slices.Contains(allowed, m)) && !slices.Contains(models, m) {
				models = append(models, m)
			}
		}
	}
	slices.Sort(models)
	return models
}
func (s *server) accounts(w http.ResponseWriter, r *http.Request) {
	pol, err := readPolicy(s.db)
	if err != nil {
		report(w, err)
		return
	}
	list, err := s.inventory(s.db, pol, time.Now().UTC(), r.URL.Query().Get("nodeId"))
	if err != nil {
		report(w, err)
		return
	}
	respond(w, 200, list)
}
func (s *server) overview(w http.ResponseWriter, r *http.Request) {
	tx, err := s.db.BeginTx(r.Context(), nil)
	if err != nil {
		report(w, err)
		return
	}
	defer tx.Rollback()
	now := time.Now().UTC()
	pol, err := readPolicy(tx)
	if err != nil {
		report(w, err)
		return
	}
	list, err := s.inventory(tx, pol, now, "")
	if err != nil {
		report(w, err)
		return
	}
	var online, ready, unknown, pending, requests int
	var input, output *int64
	var balance, consumed big.Rat
	var known, total *string
	for _, a := range list {
		if a.Availability == "ready" {
			ready++
		}
		if a.AvailableCredits == nil || a.Availability == "unknown_quota" {
			unknown++
		}
		switch a.Availability {
		case "ready", "busy", "exhausted":
			if a.AvailableCredits != nil {
				balance.Add(&balance, &a.balance)
				v := amount(&balance)
				known = &v
			}
		}
	}
	nodes, err := tx.Query(`SELECT ip,version,protocol FROM nodes WHERE enabled=1 AND pin IS NOT NULL AND NOT EXISTS(SELECT 1 FROM clock_alerts WHERE node=nodes.id) AND seen BETWEEN ? AND ?`, now.Unix()-50, now.Unix()+1)
	if err != nil {
		report(w, err)
		return
	}
	for nodes.Next() {
		var ip, version string
		var proto int
		if err = nodes.Scan(&ip, &version, &proto); err != nil {
			nodes.Close()
			report(w, err)
			return
		}
		if s.allowed(ip) && workerIssue(version, proto) == "" {
			online++
		}
	}
	if err = nodes.Err(); err != nil {
		report(w, err)
		return
	}
	if err = tx.QueryRow(`SELECT sum(n),sum(p),sum(i),sum(o) FROM (
 SELECT count(*) n,coalesce(sum(settlement='pending'),0) p,sum(input_tokens) i,sum(output_tokens) o FROM executions WHERE conflict=0
 UNION ALL SELECT requests,0,inputs,outputs FROM archived_usage)`).Scan(&requests, &pending, &input, &output); err != nil {
		report(w, err)
		return
	}
	var conflicts int
	if err = tx.QueryRow(`SELECT count(*) FROM executions WHERE conflict=1`).Scan(&conflicts); err != nil {
		report(w, err)
		return
	}
	bills, err := tx.Query(`SELECT credits,count(*) FROM executions WHERE settlement='confirmed' AND conflict=0 GROUP BY credits UNION ALL SELECT bucket,requests FROM archived_usage WHERE bucket!=''`)
	if err != nil {
		report(w, err)
		return
	}
	for bills.Next() {
		var value string
		var count int64
		if err = bills.Scan(&value, &count); err != nil {
			bills.Close()
			report(w, err)
			return
		}
		var v big.Rat
		if addAmount(&v, value) {
			consumed.Add(&consumed, v.Mul(&v, big.NewRat(count, 1)))
			text := amount(&consumed)
			total = &text
		}
	}
	if err = bills.Err(); err != nil {
		report(w, err)
		return
	}
	rules, err := readRequestPolicy(tx)
	if err != nil {
		report(w, err)
		return
	}
	if err = tx.Commit(); err != nil {
		report(w, err)
		return
	}
	respond(w, 200, map[string]any{"asOf": now, "onlineNodes": online, "readyAccounts": ready, "unknownBalances": unknown, "knownCredits": known, "pendingCount": pending + conflicts, "models": rules.visible(modelList(list, nil)), "requestCount": requests + conflicts, "inputTokens": input, "outputTokens": output, "confirmedCredits": total})
}
