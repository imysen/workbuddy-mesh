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
	Checkin                  *checkinEntry `json:"checkin,omitempty"`
	Label                    string        `json:"label"`
	NodeID                   string        `json:"nodeId"`
	Enabled                  bool          `json:"isEnabled"`
	GeneratedAt              time.Time     `json:"generatedAt"`
	Account                  p.Account     `json:"account"`
	Availability             string        `json:"availability"`
	AvailableCredits         *string       `json:"availableCredits"`
	NextExpiry               *time.Time    `json:"nextExpiry"`
	epoch                    int64
	ip, pin                  string
	largeRequests            bool
	models                   []string
	balance, expiring        big.Rat
	busy, nodeBusy, capacity int
	belowFloor, explore      bool
	lastModel                int64
	idleBonus                big.Rat
	unitCost                 *big.Rat
}

func (a *accountView) nodeFull() bool {
	return a.capacity != p.UnboundedCapacity && a.nodeBusy >= a.capacity
}

func (a *accountView) accountFull() bool {
	if a.capacity == p.UnboundedCapacity && a.Account.Capacity == 0 {
		return false
	}
	return a.busy >= a.Account.Capacity
}

// Domestic credit packages compete by their first expiry day, not by second.
func expiryDay(t time.Time) int {
	local := t.In(beijingTime)
	return local.Year()*1000 + local.YearDay()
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
			if a.NextExpiry == nil || expiryDay(*batch.ExpiresAt) < expiryDay(*a.NextExpiry) {
				a.NextExpiry = batch.ExpiresAt
				a.expiring.SetInt64(0)
			}
			if expiryDay(*a.NextExpiry) == expiryDay(*batch.ExpiresAt) {
				if batch.ExpiresAt.Before(*a.NextExpiry) {
					a.NextExpiry = batch.ExpiresAt
				}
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
  n.version,n.protocol,n.ip,n.pin,n.enabled,coalesce(n.seen,0),n.large_requests,r.epoch,r.state,r.models,r.capacity,r.in_flight,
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
		if err = rows.Scan(&a.Label, &a.NodeID, &a.Enabled, &generated, &info, &a.epoch, &lease, &present, &blocked, &version, &proto, &a.ip, &a.pin, &enabled, &seen, &a.largeRequests, &epoch, &state, &models, &a.capacity, &reported, &a.nodeBusy, &a.busy, &skew); err != nil {
			return nil, err
		}
		if err = json.Unmarshal([]byte(info), &a.Account); err != nil {
			return nil, err
		}
		var advertised []string
		if err = json.Unmarshal([]byte(models), &advertised); err != nil {
			return nil, err
		}
		advertised = rawIDs(advertised)
		a.Account.Models = rawIDs(a.Account.Models)
		// Preserve the later cooldown if an older Worker reported both spellings.
		for id, until := range a.Account.Limited {
			if !until.After(now) {
				delete(a.Account.Limited, id)
				delete(a.Account.LimitInfo, id)
				continue
			}
			if raw, ok := strings.CutPrefix(id, "cn:"); ok {
				if until.After(a.Account.Limited[raw]) {
					a.Account.Limited[raw] = until
					if info, ok := a.Account.LimitInfo[id]; ok {
						a.Account.LimitInfo[raw] = info
					} else {
						delete(a.Account.LimitInfo, raw)
					}
				}
				delete(a.Account.Limited, id)
				delete(a.Account.LimitInfo, id)
			}
		}
		for _, m := range a.Account.Models {
			if slices.Contains(advertised, m) && !a.Account.Limited[m].After(now) {
				a.models = append(a.models, m)
			}
		}
		a.GeneratedAt = utc(generated)
		a.busy = max(a.busy, a.Account.InFlight)
		if pol.Advanced != nil && a.capacity == p.UnboundedCapacity {
			// Modern Workers take this request's limit from execution options.
			// A policy change need not wait for the next snapshot round-trip.
			a.Account.Capacity = pol.Advanced.Concurrency
		} else if pol.Advanced != nil && pol.Advanced.Concurrency > 0 {
			a.Account.Capacity = min(a.Account.Capacity, pol.Advanced.Concurrency)
		}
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
		case a.Account.State == "busy" || a.accountFull() || a.nodeFull():
			a.Availability = "busy"
		default:
			a.Availability = "ready"
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

// Rank only eligible candidates. Exploration uses a real request when the last
// measured rate is stale. It never probes the provider or retries a request.
func rankCandidates(db queryer, list []accountView, model string, o *options, now time.Time) error {
	floor := big.NewRat(int64(o.Floor), 1)
	var lowest, highest *big.Rat
	for i := range list {
		a := &list[i]
		if a.Availability != "ready" || !slices.Contains(a.models, model) {
			continue
		}
		a.belowFloor = a.balance.Cmp(floor) < 0
		if o.ExpiryHours == 0 || a.NextExpiry != nil && a.NextExpiry.After(now.Add(time.Duration(o.ExpiryHours)*time.Hour)) {
			a.NextExpiry = nil
		}
		if o.Idle == 0 && o.Explore == 0 {
			continue
		}
		var last, lastModel int64
		var credits *string
		var tokens *int64
		err := db.QueryRow(`SELECT coalesce((SELECT max(created) FROM executions WHERE account=?),0),
 coalesce((SELECT created FROM executions WHERE account=? AND model=? ORDER BY created DESC LIMIT 1),0), recent.credits,recent.tokens
 FROM (SELECT 1) LEFT JOIN (SELECT credits,input_tokens+output_tokens tokens FROM executions WHERE account=? AND model=? AND settlement='confirmed' AND conflict=0 AND state='finished' AND json_extract(receipt,'$.outcome')='succeeded' AND credits IS NOT NULL AND input_tokens+output_tokens>0 ORDER BY created DESC LIMIT 1) recent ON 1`, a.Account.AccountRef, a.Account.AccountRef, model, a.Account.AccountRef, model).Scan(&last, &lastModel, &credits, &tokens)
		if err != nil {
			return err
		}
		a.idleBonus.SetFloat64(min(o.IdleCap, max(0, now.Sub(utc(last)).Hours()*o.Idle)))
		if o.Explore > 0 && credits != nil && tokens != nil && *tokens > 0 {
			if cost, ok := new(big.Rat).SetString(*credits); ok {
				a.unitCost = cost.Quo(cost, big.NewRat(*tokens, 1))
				a.lastModel = lastModel
				if lowest == nil || a.unitCost.Cmp(lowest) < 0 {
					lowest = a.unitCost
				}
				if highest == nil || a.unitCost.Cmp(highest) > 0 {
					highest = a.unitCost
				}
			}
		}
	}
	if lowest != nil && lowest.Cmp(highest) < 0 {
		var recent int64
		for i := range list {
			a := &list[i]
			if a.unitCost != nil && a.unitCost.Cmp(lowest) == 0 {
				recent = max(recent, a.lastModel)
			}
		}
		if now.Sub(utc(recent)) >= time.Duration(o.Explore)*time.Second {
			for i := range list {
				a := &list[i]
				a.explore = a.unitCost != nil && a.unitCost.Cmp(lowest) == 0
			}
		}
	}
	return nil
}
func better(a, b *accountView, strategy string) bool {
	if a.belowFloor != b.belowFloor {
		return !a.belowFloor
	}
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
	if a.NextExpiry != nil && expiryDay(*a.NextExpiry) != expiryDay(*b.NextExpiry) {
		return a.NextExpiry.Before(*b.NextExpiry)
	}
	if a.explore != b.explore {
		return a.explore
	}
	left, right := &a.balance, &b.balance
	if a.NextExpiry != nil {
		left, right = &a.expiring, &b.expiring
	}
	if cmp := new(big.Rat).Add(left, &a.idleBonus).Cmp(new(big.Rat).Add(right, &b.idleBonus)); cmp != 0 {
		return cmp > 0
	}
	if a.busy != b.busy {
		return a.busy < b.busy
	}
	return a.Account.AccountRef < b.Account.AccountRef
}
func choose(rows []accountView, model, sticky, strategy string) (*accountView, bool) {
	var best, softSticky *accountView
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
			if !a.belowFloor {
				return a, busy
			}
			softSticky = a
		}
		if best == nil || better(a, best, strategy) {
			best = a
		}
	}
	if best != nil && best.belowFloor && softSticky != nil {
		return softSticky, busy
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
	now := time.Now().UTC()
	list, err := s.inventory(s.db, pol, now, r.URL.Query().Get("nodeId"))
	if err == nil {
		err = todayCheckins(s.db, list, now)
	}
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
