package worker

import (
	"context"
	"net/http"
	"time"

	p "workbuddymesh/internal/protocol"
)

func (e *engine) publishSnapshot(ctx context.Context) bool {
	e.publishMu.Lock()
	defer e.publishMu.Unlock()
	snap := e.snapshot()
	if snap.Validate() != nil {
		return false
	}
	_, err := e.post(ctx, "snapshots", snap, nil)
	return err == nil
}

// This endpoint never dispatches chat or rotates a credential.
func (e *engine) balance(w http.ResponseWriter, r *http.Request) {
	var in p.CatalogRequest
	if !readJSON(w, r, 4096, &in) {
		return
	}
	if !e.manualMu.TryLock() {
		bad(w, 409, "busy")
		return
	}
	defer e.manualMu.Unlock()
	e.maintainFor(r.Context(), in.AccountRef, &in)
	if !e.publishSnapshot(r.Context()) {
		bad(w, 503, "snapshot")
		return
	}
	w.WriteHeader(204)
}
func (e *engine) refreshModels(w http.ResponseWriter, r *http.Request) {
	var in p.CatalogRequest
	if !readJSON(w, r, 4096, &in) {
		return
	}
	if !e.manualMu.TryLock() {
		bad(w, 409, "busy")
		return
	}
	defer e.manualMu.Unlock()
	out, f := e.queryModels(r.Context(), in)
	if f.code != "" {
		reject(w, f, "before_send")
		return
	}
	// The directory response is independent of snapshot delivery. Schedule an update
	// through the ordinary serialized publisher, without polling billing again.
	signal(e.updates)
	reply(w, 200, out)
}
func (e *engine) queryModels(ctx context.Context, in p.CatalogRequest) (p.CatalogResult, failure) {
	e.mu.Lock()
	a := e.state.Accounts[in.AccountRef]
	now := time.Now()
	if a == nil || in.Epoch != e.state.Epoch || a.Owner != in.OwnerEpoch || !e.activeLocked() || !a.leased(now) || e.adapter == nil || a.maintenance != maintenanceIdle || a.State != "ready" || now.Before(a.RetryAt) || a.Secret.ExpiresAt == nil || !a.Secret.ExpiresAt.After(now.Add(45*time.Second)) {
		e.mu.Unlock()
		return p.CatalogResult{}, failure{"notReady", 409, 0}
	}
	a.maintenance = maintenanceShared
	secret, deadline := a.Secret, a.lease.Add(-leaseMargin)
	e.mu.Unlock()
	call, cancel := context.WithDeadline(ctx, minTime(deadline, time.Now().Add(5*time.Second)))
	defer cancel()
	out, f := e.adapter.Models(call, secret)
	e.mu.Lock()
	defer e.mu.Unlock()
	a.maintenance = maintenanceIdle
	if e.state.Accounts[in.AccountRef] != a || a.Owner != in.OwnerEpoch || in.Epoch != e.state.Epoch || !e.activeLocked() || !a.leased(time.Now()) {
		return p.CatalogResult{}, failure{"staleOwner", 409, 0}
	}
	if f.code != "" {
		if a.acceptMaintenance("ready", f) && (terminalAuth(f.code) || f.code == "authorizationRequired" || f.code == "upstreamQueued" || f.code == "gatewayAuth") {
			a.failAt(f, "models")
			signal(e.updates)
			_ = e.saveLocked()
		}
		return p.CatalogResult{}, f
	}
	if call.Err() != nil || out.Validate() != nil {
		return p.CatalogResult{}, failure{"invalidCatalog", 502, 0}
	}
	if !out.Partial || len(a.Models) == 0 {
		a.Models = out.Models
	}
	if e.saveLocked() != nil {
		return p.CatalogResult{}, failure{"storage", 503, 0}
	}
	return out, failure{}
}
