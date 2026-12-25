package center

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"time"
	"unicode"

	"workbuddymesh/internal/protocol"
)

func readMachine(raw string) *protocol.Machine {
	if raw == "" || len(raw) > 1024 {
		return nil
	}
	b, err := base64.RawURLEncoding.DecodeString(raw)
	var m protocol.Machine
	if err != nil || json.Unmarshal(b, &m) != nil || (m.Mode != "docker" && m.Mode != "binary") {
		return nil
	}
	if m.CPUs < 1 || m.CPUs > 65536 || m.MemoryMiB < 0 || m.MemoryMiB > 1<<40 {
		return nil
	}
	if m.OS == "" || len(m.OS) > 128 || len(m.Kernel) > 128 || strings.IndexFunc(m.OS+m.Kernel, unicode.IsControl) >= 0 {
		return nil
	}
	if m.Egress != nil && !m.Egress.Valid() {
		m.Egress = nil
	}
	return &m
}

type nodeSLA struct {
	Start   time.Time    `json:"start"`
	Samples int          `json:"samples"`
	Online  int          `json:"online"`
	Hourly  [24]*float64 `json:"hourly"`
}

// Sample independently of page visits. A stopped Center or a disabled Worker
// contributes no samples. Never infer downtime before the first heartbeat.
func (s *server) sampleNodes(ctx context.Context, now time.Time) error {
	rows, err := s.db.QueryContext(ctx, listNodesSQL)
	if err != nil {
		return err
	}
	var nodes []node
	for rows.Next() {
		n, err := s.scan(rows)
		if err != nil {
			rows.Close()
			return err
		}
		if n.Enabled && n.Pin != "" && n.Seen != nil {
			nodes = append(nodes, n)
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	minute := now.Unix() / 60
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err = tx.ExecContext(ctx, `DELETE FROM node_samples WHERE minute<=?`, minute-1440); err != nil {
		return err
	}
	for _, n := range nodes {
		if _, err = tx.ExecContext(ctx, `INSERT OR IGNORE INTO node_samples(minute,node,online) SELECT ?,id,? FROM nodes WHERE id=? AND pin=? AND enabled=1`, minute, n.State == "online", n.ID, n.Pin); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (s *server) nodeMetrics(ctx context.Context, nodes []node, now time.Time) error {
	if len(nodes) == 0 {
		return nil
	}
	byID := map[string]*node{}
	for i := range nodes {
		byID[nodes[i].ID] = &nodes[i]
	}
	rows, err := s.db.QueryContext(ctx, `SELECT node,info FROM node_machine`)
	if err != nil {
		return err
	}
	for rows.Next() {
		var id, raw string
		if err := rows.Scan(&id, &raw); err != nil {
			rows.Close()
			return err
		}
		if n := byID[id]; n != nil {
			n.Machine = readMachine(raw)
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	start := now.Unix()/60 - 1439
	rows, err = s.db.QueryContext(ctx, `SELECT node,(minute-?)/60 AS bucket,count(*),sum(online) FROM node_samples WHERE minute BETWEEN ? AND ? GROUP BY node,bucket`, start, start, start+1439)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		var idx, total, online int
		if err := rows.Scan(&id, &idx, &total, &online); err != nil {
			return err
		}
		n := byID[id]
		if n == nil {
			continue
		}
		if n.SLA == nil {
			n.SLA = &nodeSLA{Start: time.Unix(start*60, 0).UTC()}
		}
		n.SLA.Samples += total
		n.SLA.Online += online
		pct := float64(online) * 100 / float64(total)
		n.SLA.Hourly[idx] = &pct
	}
	return rows.Err()
}

// Probe only the pinned Worker. A successful inbound request is not evidence
// of a working return path and must not extend the heartbeat or account leases.
func (s *server) checkNode(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	n, err := s.getNode(id)
	if err != nil {
		dbError(w, err)
		return
	}
	if !n.Enabled || n.Pin == "" || !s.allowed(n.IP) {
		fail(w, 409, "not_ready", "请先启用节点并完成绑定，确认隧道地址在允许范围内。")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 6*time.Second)
	defer cancel()
	started := time.Now()
	res, err := s.call(ctx, n, "health", nil)
	if err != nil {
		fail(w, 502, "unreachable", "无法连接 Worker，请检查 WireGuard、证书及 Worker 服务。")
		return
	}
	defer res.Body.Close()
	var h struct {
		NodeID, Version, Arch string
		UptimeSeconds         *int64
	}
	b, err := io.ReadAll(io.LimitReader(res.Body, 4097))
	if err != nil || res.StatusCode != 200 || len(b) > 4096 || json.Unmarshal(b, &h) != nil || h.NodeID != id || !tag.MatchString(h.Version) || !tag.MatchString(h.Arch) || h.UptimeSeconds == nil || *h.UptimeSeconds < 0 {
		fail(w, 502, "invalid_health", "Worker 健康响应与登记不符。")
		return
	}
	ms := time.Since(started).Milliseconds()
	current, err := s.getNode(id)
	if err != nil {
		dbError(w, err)
		return
	}
	if !current.Enabled || current.Pin != n.Pin || current.IP != n.IP {
		fail(w, 409, "changed", "节点登记已变化，请刷新后重试。")
		return
	}
	active, err := s.loadStoredRelease()
	if err != nil {
		dbError(w, err)
		return
	}
	current.Version = h.Version
	current.Arch = h.Arch
	current.Uptime = *h.UptimeSeconds
	current.VersionIssue = workerIssue(h.Version, current.Protocol)
	if current.State == "online" && current.VersionIssue != "" {
		current.State = current.VersionIssue
	}
	current.compareWorker(active)
	respond(w, 200, map[string]any{"node": current, "latencyMs": ms})
}
