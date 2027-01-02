package worker

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"slices"
	"strconv"
	"sync"
	"time"

	p "workbuddymesh/internal/protocol"
)

func (e *engine) post(ctx context.Context, path string, in, out any) (int, error) {
	data, err := json.Marshal(in)
	if err != nil {
		return 0, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, e.svc.cfg.CenterURL+"/internal/v1/"+path, bytes.NewReader(data))
	if err != nil {
		return 0, err
	}
	req.Header.Set("Content-Type", "application/json")
	if path == "node-sessions" {
		req.Header.Set("X-Mesh-Time", time.Now().UTC().Format(time.RFC3339Nano))
	}
	req.GetBody = nil
	resp, err := e.svc.client.Do(req)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	if out == nil && resp.StatusCode == 204 {
		if path == "snapshots" {
			capLimit, err := strconv.Atoi(resp.Header.Get("X-Mesh-Concurrency"))
			if err != nil || capLimit < 0 || capLimit > p.MaxAccountConcurrency {
				capLimit = 1
			}
			if capLimit == 0 {
				capLimit = p.UnboundedCapacity
			}
			empty, err := strconv.Atoi(resp.Header.Get("X-Mesh-Empty-Seconds"))
			e.mu.Lock()
			e.accountCapacity = capLimit
			e.emptySeconds = nil
			if err == nil && empty >= 0 && empty <= 604800 {
				e.emptySeconds = &empty
			}
			e.mu.Unlock()
		}
		return 204, nil
	}
	if out == nil || resp.StatusCode != 200 {
		return resp.StatusCode, errors.New("中控未确认请求")
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, 32<<10))
	if err != nil {
		return 200, err
	}
	if err := p.Decode(b, out); err != nil {
		return 200, err
	}
	if path == "node-sessions" {
		// Negotiate before the first snapshot and again after a center rollback.
		e.mu.Lock()
		e.reportNames = resp.Header.Get("X-Mesh-Account-Names") == "1"
		e.reportReview = resp.Header.Get("X-Mesh-Review-Result") == "1"
		e.reportLimits = resp.Header.Get("X-Mesh-Model-Limits") == "1"
		e.mu.Unlock()
	}
	return 200, nil
}

// 启动意图落盘后才发送。若上次丢失应答，恢复上次登记的代次，再为本进程申请新代次。
func (e *engine) sessionStep(ctx context.Context) bool {
	for {
		e.mu.Lock()
		if e.broken {
			e.mu.Unlock()
			return false
		}
		boot := e.state.PendingBoot
		expected := e.state.Epoch
		if boot == "" {
			boot = e.bootID
			expected--
		}
		e.mu.Unlock()
		in := p.NodeSessionRequest{NodeID: e.svc.cfg.NodeID, BootID: boot, ExpectedEpoch: expected}
		var out p.NodeSessionResponse
		status, err := e.post(ctx, "node-sessions", in, &out)
		e.mu.Lock()
		if err != nil || out.NodeID != in.NodeID || out.Epoch != expected+1 {
			if status == 403 || status == 409 || err == nil {
				e.enabled = false
			}
			e.mu.Unlock()
			return false
		}
		if e.state.PendingBoot != "" {
			e.state.Epoch = out.Epoch
			e.state.PendingBoot = ""
			if boot != e.bootID {
				e.state.PendingBoot = e.bootID
			}
			if e.saveLocked() != nil {
				e.mu.Unlock()
				return false
			}
		}
		if boot != e.bootID {
			e.mu.Unlock()
			continue
		}
		if !out.IsEnabled {
			e.enabled = false
			e.identityKey = nil
			for _, a := range e.state.Accounts {
				a.lease = time.Time{}
			}
			e.mu.Unlock()
			return false
		}
		if len(e.identityKey) == 0 {
			e.mu.Unlock()
			var secret struct {
				Key string `json:"key"`
			}
			_, err := e.post(ctx, "identity-key", map[string]any{"nodeId": out.NodeID, "epoch": out.Epoch}, &secret)
			if err != nil {
				return false
			}
			key, err := hex.DecodeString(secret.Key)
			if err != nil || len(key) != 32 {
				return false
			}
			e.mu.Lock()
			e.identityKey = key
		}
		e.session = true
		e.enabled = true
		e.activeLocked()
		e.mu.Unlock()
		return true
	}
}

func (e *engine) renew(ctx context.Context, ref string) {
	e.mu.Lock()
	a := e.state.Accounts[ref]
	if !e.activeLocked() || a == nil {
		e.mu.Unlock()
		return
	}
	in := p.OwnershipRequest{NodeID: e.svc.cfg.NodeID, Epoch: e.state.Epoch, AccountRef: ref, OwnerEpoch: a.Owner, IdentityTag: a.Tag}
	e.mu.Unlock()
	var out p.OwnershipResponse
	status, err := e.post(ctx, "ownership", in, &out)
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.state.Accounts[ref] != a || e.state.Epoch != in.Epoch {
		return
	}
	if status == 403 || status == 409 {
		a.lease = time.Time{}
		return
	}
	if err == nil && out.LeaseUntil.After(time.Now().Add(70*time.Second)) {
		a.lease = time.Time{}
		return
	}
	if err == nil && out.NodeID == in.NodeID && out.Epoch == in.Epoch && out.AccountRef == ref && out.OwnerEpoch == a.Owner && out.LeaseUntil.After(a.lease) && out.LeaseUntil.Before(time.Now().Add(70*time.Second)) {
		a.lease = out.LeaseUntil
	}
}
func (e *engine) claim(ctx context.Context, id string) {
	e.mu.Lock()
	t := e.state.Tasks[id]
	if t == nil || t.Pending == nil || !e.activeLocked() || e.expireLocked(t) || t.Request.Epoch != e.state.Epoch {
		e.mu.Unlock()
		return
	}
	req := t.Request
	if old := e.state.Accounts[req.AccountRef]; old != nil {
		if old.inFlight != 0 || old.maintenance != maintenanceIdle {
			e.mu.Unlock()
			return
		}
		// Block new dispatches for this generation during the ownership transaction.
		old.maintenance = maintenanceExclusive
		defer func() { e.mu.Lock(); old.maintenance = maintenanceIdle; e.mu.Unlock() }()
	}
	in := p.OwnershipRequest{NodeID: req.NodeID, Epoch: req.Epoch, AccountRef: req.AccountRef, OwnerEpoch: req.OwnerEpoch, AuthorizationID: id, IdentityTag: t.Tag}
	e.mu.Unlock()
	var out p.OwnershipResponse
	status, err := e.post(ctx, "ownership", in, &out)
	e.mu.Lock()
	defer e.mu.Unlock()
	if t.Pending == nil || !e.activeLocked() || e.state.Epoch != in.Epoch {
		return
	}
	if err != nil && status != 409 && status != 403 {
		return
	}
	if err == nil && out.LeaseUntil.After(time.Now().Add(70*time.Second)) {
		t.finish("failed", "clockSkew", "")
		_ = e.saveLocked()
		return
	}
	if err != nil || out.NodeID != in.NodeID || out.Epoch != in.Epoch || out.OwnerEpoch != in.OwnerEpoch+1 || (in.AccountRef != "" && in.AccountRef != out.AccountRef) {
		t.finish("denied", "identityConflict", "")
		_ = e.saveLocked()
		return
	}
	if old := e.state.Accounts[out.AccountRef]; old != nil && (old.Owner != req.OwnerEpoch || old.Tag != t.Tag || old.Ref != req.AccountRef) {
		t.finish("denied", "identityMismatch", "")
		_ = e.saveLocked()
		return
	}
	a := &localAccount{Ref: out.AccountRef, Owner: out.OwnerEpoch, Tag: t.Tag, Secret: *t.Pending, State: "unavailable", Models: []string{}, lease: out.LeaseUntil}
	if old := e.state.Accounts[a.Ref]; old != nil {
		a.CheckedDay, a.UncertainDay = old.CheckedDay, old.UncertainDay
		if a.Secret.Nickname == "" {
			a.Secret.Nickname = old.Secret.Nickname
		}
	}
	e.state.Accounts[a.Ref] = a
	t.finish("authorized", "", a.Ref)
	_ = e.saveLocked()
}
func (e *engine) poll(ctx context.Context, id string) {
	e.mu.Lock()
	t := e.state.Tasks[id]
	if !e.activeLocked() || t == nil || t.starting || t.Progress.Status != "pending" || e.expireLocked(t) || t.Request.Epoch != e.state.Epoch {
		e.mu.Unlock()
		return
	}
	if time.Now().Before(t.nextPoll) {
		e.mu.Unlock()
		return
	}
	t.nextPoll = time.Now().Add(3 * time.Second)
	waiting := t.Pending == nil
	opaque := bytes.Clone(t.Opaque)
	e.mu.Unlock()
	if waiting {
		if e.adapter == nil || len(opaque) == 0 {
			return
		}
		call, cancel := context.WithTimeout(ctx, 6*time.Second)
		defer cancel()
		c, f := e.adapter.Poll(call, opaque)
		if ctx.Err() != nil {
			return
		}
		if f.code != "" {
			if f.code == "networkError" || f.code == "upstreamQueued" {
				e.mu.Lock()
				t.nextPoll = time.Now().Add(time.Duration(max(6, f.wait)) * time.Second)
				e.mu.Unlock()
				return
			}
			e.mu.Lock()
			if t.Progress.Status == "pending" {
				status := "failed"
				if f.code == "authorizationDenied" {
					status = "denied"
				}
				if f.code == "authorizationExpired" {
					status = "expired"
				}
				t.finish(status, f.code, "")
				_ = e.saveLocked()
			}
			e.mu.Unlock()
			return
		}
		if c == nil {
			return
		}
		if err := e.stage(id, *c); err != nil {
			e.mu.Lock()
			if t.Progress.Status == "pending" {
				t.finish("failed", "invalidIdentity", "")
				_ = e.saveLocked()
			}
			e.mu.Unlock()
			return
		}
	}
	e.claim(ctx, id)
}

// 使用账号本地互斥标志合并刷新；只有相同的归属版本才允许写回。刷新意图先落盘，防止崩溃后复用旧令牌。
func (e *engine) maintain(ctx context.Context, ref string) { e.maintainFor(ctx, ref, nil) }
func (e *engine) maintainFor(ctx context.Context, ref string, demand *p.CatalogRequest) {
	e.mu.Lock()
	a := e.state.Accounts[ref]
	now := time.Now()
	if e.adapter == nil || !e.activeLocked() || a == nil || !a.leased(now) || a.maintenance != maintenanceIdle || a.held() || now.Before(a.RetryAt) {
		e.mu.Unlock()
		return
	}
	refreshing := a.Secret.ExpiresAt != nil && !a.Secret.ExpiresAt.After(now.Add(45*time.Second))
	if a.inFlight > 0 && (refreshing || a.State != "ready") {
		e.mu.Unlock()
		return
	}
	review := a.State == "auth_pending"
	if demand != nil && (a.Owner != demand.OwnerEpoch || e.state.Epoch != demand.Epoch || a.State != "ready" || refreshing || now.Sub(a.checked) < 10*time.Second) {
		e.mu.Unlock()
		return
	}
	if review {
		// Persist consumption of the single probe before it can reach the network.
		a.State = "auth_review"
		if e.saveLocked() != nil || refreshing {
			e.mu.Unlock()
			return
		}
	}
	if !refreshing && a.State == "ready" && demand == nil && !a.NeedsBalance && a.Observed != nil && now.Sub(*a.Observed) < 12*time.Hour {
		e.mu.Unlock()
		return
	}
	// Account-specific permissions are discovered on enrollment and credential rotation.
	// Routine balance polling never queries the public model directory.
	models := a.Models
	modelsOnly := review && a.CheckScope == "models"
	packages, observed := a.Packages, a.Observed
	initialState, balanceSeq := a.State, a.balanceSeq
	a.maintenance = maintenanceShared
	secret := a.Secret
	deadline := a.lease.Add(-leaseMargin)
	if refreshing {
		a.maintenance = maintenanceExclusive
		a.RefreshStarted = true
		if e.saveLocked() != nil {
			a.maintenance = maintenanceIdle
			e.mu.Unlock()
			return
		}
	}
	e.mu.Unlock()
	call, cancel := context.WithDeadline(ctx, minTime(deadline, time.Now().Add(10*time.Second)))
	defer cancel()
	defer func() { e.mu.Lock(); a.maintenance = maintenanceIdle; e.mu.Unlock() }()
	if refreshing {
		fresh, f := e.adapter.Refresh(call, secret)
		e.mu.Lock()
		a.RefreshStarted = false
		if e.state.Accounts[ref] != a || !e.activeLocked() || !a.leased(time.Now()) {
			a.State = "refresh_unknown"
			_ = e.saveLocked()
			e.mu.Unlock()
			return
		}
		if f.code != "" || fresh.Subject != secret.Subject || fresh.ExpiresAt != nil && !fresh.ExpiresAt.After(time.Now()) {
			if !terminalAuth(f.code) {
				f = failure{"refreshUnknown", 502, 0}
			}
			a.fail(f)
			_ = e.saveLocked()
			e.mu.Unlock()
			return
		}
		a.Secret = fresh
		secret = fresh
		if e.saveLocked() != nil {
			e.mu.Unlock()
			return
		}
		// The new credential is durable. Directory and billing reads no
		// longer need to exclude requests made with that credential.
		a.maintenance = maintenanceShared
		e.mu.Unlock()
	}
	if call.Err() != nil {
		return
	}
	var f failure
	scope := "quota"
	if modelsOnly || !review && (len(models) == 0 || refreshing) {
		scope = "models"
		var result p.CatalogResult
		result, f = e.adapter.Models(call, secret)
		if review && result.Partial && f.code == "" {
			f = failure{"partialCatalog", 502, 0}
		}
		if f.code == "" && (!result.Partial || len(models) == 0) {
			models = result.Models
		}
	}
	if f.code == "" && !modelsOnly {
		scope = "quota"
		packages, observed, f = e.adapter.Quota(call, secret)
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.state.Accounts[ref] != a || !e.activeLocked() || !a.leased(time.Now()) || ctx.Err() != nil {
		return
	}
	// A chat may have exhausted the account or triggered an auth review while
	// billing was in flight. A late observation must not make it ready again.
	if !a.acceptMaintenance(initialState, f) {
		return
	}
	view := p.Account{AccountRef: a.Ref, OwnerEpoch: a.Owner, State: "ready", Models: models, Capacity: 1, Packages: packages, QuotaObservedAt: observed}
	if f.code == "" && (view.Validate() != nil || len(models) == 0 || observed != nil && (observed.After(time.Now()) || a.Observed != nil && observed.Before(*a.Observed))) {
		f = failure{"invalidCatalog", 502, 0}
	}
	if review {
		// A successful billing probe cannot attest to a chat permission.
		if !terminalAuth(f.code) && (f.code != "" || a.CheckScope == "chat") {
			a.State = "auth_review"
			a.ReviewResult = "inconclusive"
			if f.code == "" && observed != nil {
				a.ReviewResult = "quota_ok"
				a.Packages, a.Observed = packages, observed
				a.NeedsBalance = false
				a.checked = time.Now()
			} else if f.code == "authorizationRequired" {
				a.ReviewResult = "denied"
			}
			_ = e.saveLocked()
			return
		}
		a.State = "unavailable"
		a.CheckScope = ""
	}
	if f.code != "" {
		a.failAt(f, scope)
	} else {
		if !modelsOnly {
			// A chat completed after the query started. Its debit may be missing.
			a.NeedsBalance = a.balanceSeq != balanceSeq
			a.checked = time.Now()
		}
		a.State = "ready"
		a.Models = models
		a.Packages = packages
		a.Observed = observed
		a.RetryAt = time.Time{}
	}
	if e.emptySeconds != nil && (f.code == "quotaExhausted" || f.code == "" && !modelsOnly && observed != nil && knownEmpty(packages, time.Now())) {
		a.State = "exhausted"
		a.RetryAt = quotaRetry(time.Now(), *e.emptySeconds)
	}
	if f.wait > 0 {
		until := time.Now().Add(time.Duration(f.wait) * time.Second)
		if until.After(a.RetryAt) {
			a.RetryAt = until
		}
	}
	_ = e.saveLocked()
}
func minTime(a, b time.Time) time.Time {
	if a.Before(b) {
		return a
	}
	return b
}

func (e *engine) snapshot() p.Snapshot {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.sequence++
	out := p.Snapshot{NodeID: e.svc.cfg.NodeID, Epoch: e.state.Epoch, Sequence: e.sequence, GeneratedAt: time.Now().UTC(), State: "ready", Models: []string{}, Capacity: p.UnboundedCapacity, InFlight: e.total, Accounts: []p.Account{}}
	seen := map[string]bool{}
	for _, a := range e.state.Accounts {
		if !a.leased(out.GeneratedAt) {
			continue
		}
		state := a.State
		// Slot use is reported separately. The Center compares it against the
		// latest policy, so raising the limit does not leave a stale busy flag.
		if a.maintenance == maintenanceExclusive && state == "ready" {
			state = "unavailable"
		}
		if e.adapter == nil {
			state = "unavailable"
		}
		if state == "ready" && a.Secret.ExpiresAt != nil && !a.Secret.ExpiresAt.After(out.GeneratedAt.Add(leaseMargin)) {
			state = "unavailable"
		}
		item := p.Account{CredentialExpiresAt: a.Secret.ExpiresAt, AccountRef: a.Ref, OwnerEpoch: a.Owner, State: state, Models: a.Models, Capacity: max(1, e.accountCapacity), InFlight: a.inFlight, QuotaObservedAt: a.Observed, Packages: a.Packages}
		// Older centers strictly reject unknown snapshot properties.
		if e.reportNames {
			item.Nickname = a.Secret.Nickname
		}
		if state == "auth_review" && e.reportReview {
			item.ReviewResult = a.ReviewResult
		}
		if state == "auth_pending" {
			t := a.RetryAt.UTC()
			item.ReviewAt = &t
		}
		for model, until := range a.Limited {
			if until.After(out.GeneratedAt) {
				if item.Limited == nil {
					item.Limited = map[string]time.Time{}
				}
				item.Limited[model] = until
				if info, ok := a.LimitInfo[model]; ok && e.reportLimits {
					if item.LimitInfo == nil {
						item.LimitInfo = map[string]p.LimitInfo{}
					}
					item.LimitInfo[model] = info
				}
			}
		}
		out.Accounts = append(out.Accounts, item)
		for _, m := range item.Models {
			if !seen[m] {
				seen[m] = true
				out.Models = append(out.Models, m)
			}
		}
	}
	slices.Sort(out.Models)
	slices.SortFunc(out.Accounts, func(a, b p.Account) int {
		if a.AccountRef < b.AccountRef {
			return -1
		}
		if a.AccountRef > b.AccountRef {
			return 1
		}
		return 0
	})
	return out
}

// 并发上限独立于推理槽；慢节点或个别上游刷新不能占满控制连接。
func parallel(ctx context.Context, ids []string, fn func(context.Context, string)) {
	var wg sync.WaitGroup
	gate := make(chan struct{}, 4)
	for _, id := range ids {
		if ctx.Err() != nil {
			break
		}
		gate <- struct{}{}
		wg.Go(func() { defer func() { <-gate }(); fn(ctx, id) })
	}
	wg.Wait()
}
func (e *engine) syncLoop(ctx context.Context) {
	tick := time.NewTicker(3 * time.Second)
	defer tick.Stop()
	var next, nextSnapshot time.Time
	dirty := true
	for ctx.Err() == nil {
		due := !time.Now().Before(next)
		if due {
			next = time.Now().Add(6 * time.Second)
			if e.sessionStep(ctx) {
				next = time.Now().Add(15 * time.Second)
			}
		}
		e.mu.Lock()
		active := e.activeLocked()
		var tasks, accounts []string
		changed := false
		for id, t := range e.state.Tasks {
			if e.expireLocked(t) {
				changed = true
			}
			if t.Progress.Status == "pending" && e.session && (!active || t.Request.Epoch != e.state.Epoch) {
				t.finish("failed", "staleOwner", "")
				changed = true
			}
			if time.Since(t.Progress.ExpiresAt) > time.Hour {
				delete(e.state.Tasks, id)
				changed = true
			} else if t.Progress.Status == "pending" && !t.starting && !time.Now().Before(t.nextPoll) {
				tasks = append(tasks, id)
			}
		}
		if changed {
			_ = e.saveLocked()
		}
		for ref := range e.state.Accounts {
			accounts = append(accounts, ref)
		}
		e.mu.Unlock()
		if active {
			if due {
				parallel(ctx, accounts, e.renew)
			}
			parallel(ctx, tasks, e.poll)
			if len(tasks) != 0 {
				e.mu.Lock()
				accounts = nil
				for ref := range e.state.Accounts {
					accounts = append(accounts, ref)
				}
				e.mu.Unlock()
			}
			if due || len(tasks) > 0 {
				parallel(ctx, accounts, e.maintain)
			}
			if dirty || due || len(tasks) > 0 || !time.Now().Before(nextSnapshot) {
				if e.publishSnapshot(ctx) {
					nextSnapshot = time.Now().Add(9 * time.Second)
					dirty = false
				}
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		case <-e.updates:
			dirty = true
		}
	}
}
