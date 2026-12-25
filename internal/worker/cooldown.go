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
	if o == nil {
		return
	}
	switch f.code {
	case "modelLimited":
		f.wait = max(f.wait, backoff(o.SoftSeconds, o.BackoffSeconds, a.Limits[model]))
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
		a.NeedsBalance = true
		a.Failures = 0
		a.Queues = 0
		delete(a.Limits, model)
		return
	}
	if f.code == "" || f.code == "clientDisconnected" {
		return
	}
	a.previewWait(model, f, o, now)
	until := now.Add(time.Duration(f.wait) * time.Second)
	if f.code == "modelLimited" {
		if a.Limits == nil {
			a.Limits = map[string]int{}
		}
		a.Limits[model]++
		if a.Limited == nil {
			a.Limited = map[string]time.Time{}
		}
		if until.After(a.Limited[model]) {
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
