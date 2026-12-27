package center

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"slices"
	"strings"
	"time"
	p "workbuddymesh/internal/protocol"
)

func rawIDs(ids []string) []string {
	out := make([]string, 0, len(ids))
	seen := map[string]bool{}
	for _, id := range ids {
		m := strings.TrimPrefix(id, "cn:")
		if m != "" && !seen[m] {
			out = append(out, m)
			seen[m] = true
		}
	}
	return out
}

type catalogView struct {
	Models    []string   `json:"models"`
	Source    string     `json:"source"`
	Partial   bool       `json:"partial"`
	Cached    bool       `json:"cached"`
	Attempts  int        `json:"attempts"`
	UpdatedAt *time.Time `json:"updatedAt"`
	Stopped   bool       `json:"stopped"`
}

func (s *server) refreshModels(w http.ResponseWriter, r *http.Request) {
	out, err := s.catalog(r.Context(), r.Method == http.MethodPost, s.probeCatalog)
	if err != nil {
		report(w, err)
		return
	}
	rules, err := readRequestPolicy(s.db)
	if err != nil {
		report(w, err)
		return
	}
	out.Models = rules.visible(rawIDs(out.Models))
	respond(w, 200, out)
}

type modelProbe func(context.Context, accountView) (p.CatalogResult, bool)

// Sync only the selected account. The worker commits the new display name
// through its ordinary, lease-checked snapshot before acknowledging success.
func (s *server) syncProfile(w http.ResponseWriter, r *http.Request) {
	ref := r.PathValue("id")
	pol, err := readPolicy(s.db)
	if err != nil {
		report(w, err)
		return
	}
	rows, err := s.inventory(s.db, pol, time.Now().UTC(), "")
	if err != nil {
		report(w, err)
		return
	}
	for _, a := range rows {
		if a.Account.AccountRef != ref {
			continue
		}
		switch a.Availability {
		case "ready", "unknown_quota", "no_model", "exhausted":
		default:
			report(w, conflict("请在账号授权有效、节点在线且空闲时同步名称。"))
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
		defer cancel()
		res, err := s.call(ctx, node{ID: a.NodeID, IP: a.ip, Pin: a.pin}, "accounts/profile", p.CatalogRequest{AccountRef: ref, OwnerEpoch: a.Account.OwnerEpoch, Epoch: a.epoch})
		if err != nil {
			fail(w, 503, "workerUnavailable", "无法连接归属节点。")
			return
		}
		defer res.Body.Close()
		switch res.StatusCode {
		case 204:
			w.WriteHeader(204)
		case 404, 405:
			report(w, conflict("当前节点不支持同步名称，请更新 Worker。"))
		case 409:
			report(w, conflict("账号正在使用或暂不可查询，请稍后重试。"))
		case 429:
			fail(w, 429, "profileCooldown", "请间隔 30 秒再同步。")
		default:
			fail(w, 502, "profileUnavailable", "未能同步账号名称，请稍后重试。")
		}
		return
	}
	report(w, missing("账号不存在"))
}

// One cache for the domestic model page. Inference continues to rely on per-account snapshots.
func (s *server) catalog(ctx context.Context, force bool, probe modelProbe) (catalogView, error) {
	s.modelRefresh.Lock()
	defer s.modelRefresh.Unlock()
	if ctx.Err() != nil {
		return catalogView{}, ctx.Err()
	}
	ttl := 5 * time.Minute
	if s.catalogCache.Source != "upstream" || s.catalogCache.Partial {
		ttl = time.Minute
	}
	if (!force && time.Since(s.catalogAttempt) < ttl) || (force && time.Since(s.lastManual) < 30*time.Second) || (s.catalogCache.Stopped && time.Since(s.catalogAttempt) < time.Minute) {
		view := s.catalogCache
		view.Cached = true
		view.Attempts = 0
		return view, nil
	}
	pol, err := readPolicy(s.db)
	if err != nil {
		return catalogView{}, err
	}
	now := time.Now().UTC()
	rows, err := s.inventory(s.db, pol, now, "")
	if err != nil {
		return catalogView{}, err
	}
	candidates := []accountView{}
	for _, a := range rows {
		expiry := a.Account.CredentialExpiresAt
		if (a.Availability == "ready" || a.Availability == "unknown_quota") && a.busy == 0 && expiry != nil && expiry.After(now.Add(45*time.Second)) {
			candidates = append(candidates, a)
		}
	}
	slices.SortStableFunc(candidates, func(a, b accountView) int {
		return b.Account.CredentialExpiresAt.Compare(*a.Account.CredentialExpiresAt)
	})
	view := catalogView{}
	for _, a := range candidates[:min(1, len(candidates))] {
		if ctx.Err() != nil {
			return catalogView{}, ctx.Err()
		}
		view.Attempts++
		result, stop := probe(ctx, a)
		if stop {
			view.Stopped = true
			break
		}
		if result.Validate() == nil {
			if result.Partial && s.catalogCache.UpdatedAt != nil {
				view.Source = "stale"
				view.Models = s.catalogCache.Models
				view.UpdatedAt = s.catalogCache.UpdatedAt
				view.Partial = true
				break
			}
			at := time.Now().UTC()
			view.UpdatedAt = &at
			view.Models = result.Models
			view.Source = "upstream"
			view.Partial = result.Partial
			break
		}
	}
	if ctx.Err() != nil {
		return catalogView{}, ctx.Err()
	}
	if view.Source == "" {
		if s.catalogCache.UpdatedAt != nil {
			view.Source = "stale"
			view.Models = s.catalogCache.Models
			view.UpdatedAt = s.catalogCache.UpdatedAt
			view.Partial = s.catalogCache.Partial
		} else {
			view.Source = "snapshot"
			view.Models = modelList(rows, nil)
		}
	}
	s.catalogCache = view
	s.catalogAttempt = time.Now()
	if force && view.Attempts > 0 {
		s.lastManual = s.catalogAttempt
	}
	return view, nil
}

func (s *server) probeCatalog(ctx context.Context, a accountView) (p.CatalogResult, bool) {
	var out p.CatalogResult
	ctx, cancel := context.WithTimeout(ctx, 5500*time.Millisecond)
	defer cancel()
	res, err := s.call(ctx, node{ID: a.NodeID, IP: a.ip, Pin: a.pin}, "models/refresh", p.CatalogRequest{AccountRef: a.Account.AccountRef, OwnerEpoch: a.Account.OwnerEpoch, Epoch: a.epoch})
	if err != nil {
		return out, false
	}
	defer res.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(res.Body, 1<<20))
	if err != nil {
		return out, false
	}
	if res.StatusCode != http.StatusOK {
		var problem p.WorkerError
		_ = json.Unmarshal(raw, &problem)
		// Only a credential-specific expiry permits another candidate after a 403.
		expired := problem.ErrorCode == "authorizationExpired" || problem.ErrorCode == "authorizationRequired" || problem.ErrorCode == "sessionDead"
		return out, res.StatusCode == 429 || res.StatusCode == 402 || res.StatusCode == 403 && !expired
	}
	if p.Decode(raw, &out) != nil {
		return p.CatalogResult{}, false
	}
	return out, false
}
