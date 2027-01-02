package worker

import (
	"strings"
	"time"
	p "workbuddymesh/internal/protocol"
)

func knownEmpty(packages []p.Package, now time.Time) bool {
	if packages == nil {
		return false
	}
	for _, pkg := range packages {
		if pkg.ExpiresAt != nil && !pkg.ExpiresAt.After(now) {
			continue
		}
		if pkg.RemainingCredits == nil || strings.Trim(*pkg.RemainingCredits, "0.") != "" {
			return false
		}
	}
	return true
}
func quotaRetry(now time.Time, seconds int) time.Time {
	if seconds > 0 {
		return now.Add(time.Duration(seconds) * time.Second)
	}
	local := now.In(cnZone)
	return time.Date(local.Year(), local.Month(), local.Day()+1, 4, 0, 0, 0, local.Location())
}
func backoff(base, limit, count int) int {
	for count > 0 && base < limit {
		base *= 2
		count--
	}
	return min(base, limit)
}
func (a *localAccount) previewWait(model string, f *failure, o *p.ExecutionOptions, now time.Time) {
	// 2API: an explicit reset is authoritative. Chat rate limits do not
	// grow exponentially; only a missing reset uses the configured base.
	if f.code == "modelLimited" {
		if f.wait <= 0 {
			f.wait = 60
			if o != nil && o.SoftSeconds > 0 {
				f.wait = o.SoftSeconds
			}
		}
		return
	}
	if f.code == "modelUnavailable" {
		f.wait = backoff(6*3600, 24*3600, a.BlockHits[model])
		return
	}
	if o == nil {
		return
	}
	switch f.code {
	case "upstreamQueued":
		f.wait = max(f.wait, backoff(o.SoftSeconds, o.BackoffSeconds, a.Queues))
	case "quotaExhausted":
		delay := int((quotaRetry(now, o.EmptySeconds).Sub(now) + time.Second - 1) / time.Second)
		f.wait = max(f.wait, delay)
	case "networkError", "upstreamError", "incompleteResponse", "firstFrameTimeout":
		if a.Failures+1 >= o.Failures {
			f.wait = max(f.wait, backoff(o.BreakSeconds, o.BreakMaxSeconds, a.Failures+1-o.Failures))
		}
	}
}

// Called with the engine lock held. Late responses must never clear a pending
// review, a terminal authorization failure or another call's longer cooldown.
func (a *localAccount) finishChat(model, outcome string, f *failure, o *p.ExecutionOptions, now time.Time) {
	if a.held() || a.State == "auth_pending" && !terminalAuth(f.code) {
		return
	}
	if outcome == "succeeded" {
		a.balanceSeq++
		a.NeedsBalance = true
		a.Failures = 0
		a.Queues = 0
		delete(a.Limits, model)
		delete(a.BlockHits, model)
		return
	}
	if f.code == "" || f.code == "clientDisconnected" || (f.status == 400 && f.code != "modelUnavailable") || f.status == 413 || f.code == "upstreamBusy" || f.code == "emptyReasoningOnly" {
		return
	}
	a.previewWait(model, f, o, now)
	until := now.Add(time.Duration(f.wait) * time.Second)
	if f.code == "modelLimited" || f.code == "modelBusy" || f.code == "modelUnavailable" {
		if f.code == "modelUnavailable" {
			if a.BlockHits == nil {
				a.BlockHits = map[string]int{}
			}
			a.BlockHits[model] = min(2, a.BlockHits[model]+1)
		}
		if a.Limited == nil {
			a.Limited = map[string]time.Time{}
		}
		for id, end := range a.Limited {
			if !end.After(now) {
				delete(a.Limited, id)
				delete(a.LimitInfo, id)
			}
		}
		if until.After(now) && until.After(a.Limited[model]) {
			if a.LimitInfo == nil {
				a.LimitInfo = map[string]p.LimitInfo{}
			}
			a.LimitInfo[model] = p.LimitInfo{StartedAt: now.UTC(), Reason: f.code}
			a.Limited[model] = until
		}
		return
	}
	if f.code == "upstreamQueued" {
		a.Queues++
	}
	if a.State == "exhausted" && !terminalAuth(f.code) && f.code != "authorizationRequired" {
		if until.After(a.RetryAt) {
			a.RetryAt = until
		}
		return
	}
	if f.code == "networkError" || f.code == "upstreamError" || f.code == "incompleteResponse" || f.code == "firstFrameTimeout" {
		a.Failures++
	}
	previous := a.RetryAt
	a.fail(*f)
	if terminalAuth(f.code) || f.code == "authorizationRequired" {
		return
	}
	if f.wait > 0 {
		a.RetryAt = until
	}
	if previous.After(a.RetryAt) {
		a.RetryAt = previous
	}
}
