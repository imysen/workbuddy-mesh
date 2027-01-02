package worker

import (
	"net/http"
	p "workbuddymesh/internal/protocol"
)

// Only the pinned center may request erasure. A lost 204 can safely be retried.
func (e *engine) purgeAccount(w http.ResponseWriter, r *http.Request) {
	var in p.CatalogRequest
	if !readJSON(w, r, 4096, &in) {
		return
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	a := e.state.Accounts[in.AccountRef]
	if e.broken || in.Epoch != e.state.Epoch || a != nil && (a.Owner != in.OwnerEpoch || a.maintenance != maintenanceIdle || a.inFlight != 0 || a.RefreshStarted) {
		bad(w, 409, "busy")
		return
	}
	for id, t := range e.state.Tasks {
		if t.Request.AccountRef == in.AccountRef || t.Progress.AccountRef == in.AccountRef || a != nil && t.Tag != "" && t.Tag == a.Tag {
			delete(e.state.Tasks, id)
		}
	}
	delete(e.state.Accounts, in.AccountRef)
	if e.saveLocked() != nil {
		bad(w, 503, "storage")
		return
	}
	signal(e.updates)
	w.WriteHeader(204)
}
