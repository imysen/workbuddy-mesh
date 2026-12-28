package center

import (
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"regexp"
	"time"
)

// Keep ownership even if the worker is offline. A node ID cannot be reused
// while it owns credentials, including credentials not in the last snapshot.
const businessSchema = `
CREATE TABLE IF NOT EXISTS boots(
 node TEXT NOT NULL, boot TEXT NOT NULL, epoch INTEGER NOT NULL,
 PRIMARY KEY(node,boot), UNIQUE(node,epoch));
CREATE TABLE IF NOT EXISTS runtime(
 node TEXT PRIMARY KEY, epoch INTEGER NOT NULL, seq INTEGER NOT NULL DEFAULT 0, digest TEXT NOT NULL DEFAULT '',
 generated INTEGER NOT NULL DEFAULT 0, state TEXT NOT NULL DEFAULT 'draining', models TEXT NOT NULL DEFAULT '[]',
 capacity INTEGER NOT NULL DEFAULT 0, in_flight INTEGER NOT NULL DEFAULT 0);
CREATE TABLE IF NOT EXISTS auth_tasks(
 id TEXT PRIMARY KEY, admin_hash TEXT NOT NULL, node TEXT NOT NULL, epoch INTEGER NOT NULL,
 target TEXT NOT NULL, owner INTEGER NOT NULL, expires INTEGER NOT NULL, acquired TEXT NOT NULL DEFAULT '',
 acquired_owner INTEGER NOT NULL DEFAULT 0, terminal TEXT NOT NULL DEFAULT '');
CREATE INDEX IF NOT EXISTS auth_expiry ON auth_tasks(expires);
CREATE TABLE IF NOT EXISTS accounts(
 ref TEXT PRIMARY KEY, node TEXT NOT NULL, tag TEXT UNIQUE NOT NULL, owner INTEGER NOT NULL,
 epoch INTEGER NOT NULL, lease INTEGER NOT NULL, enabled INTEGER NOT NULL DEFAULT 1,
 present INTEGER NOT NULL DEFAULT 0, observed INTEGER NOT NULL DEFAULT 0, generated INTEGER NOT NULL,
 info TEXT NOT NULL, blocked TEXT NOT NULL DEFAULT '');
CREATE INDEX IF NOT EXISTS account_nodes ON accounts(node);
CREATE TABLE IF NOT EXISTS checkin_plan(id INTEGER PRIMARY KEY CHECK(id=1),enabled INTEGER NOT NULL,login INTEGER NOT NULL,hours TEXT NOT NULL);
INSERT OR IGNORE INTO checkin_plan VALUES(1,1,1,'[9,21]');
CREATE TABLE IF NOT EXISTS checkins(
 id INTEGER PRIMARY KEY, day TEXT NOT NULL, ref TEXT NOT NULL, source TEXT NOT NULL, state TEXT NOT NULL,
 at INTEGER NOT NULL, due INTEGER NOT NULL, attempt INTEGER NOT NULL, verify INTEGER NOT NULL);
CREATE INDEX IF NOT EXISTS checkin_history ON checkins(day,ref,id);
CREATE UNIQUE INDEX IF NOT EXISTS checkin_once ON checkins(day,ref) WHERE state IN ('pending','running','success','already');
CREATE INDEX IF NOT EXISTS checkin_due ON checkins(state,due);
CREATE INDEX IF NOT EXISTS checkin_blocked ON checkins(ref,due) WHERE state='limited';
CREATE TABLE IF NOT EXISTS account_labels(ref TEXT PRIMARY KEY, label TEXT NOT NULL);
CREATE TRIGGER IF NOT EXISTS remove_runtime AFTER DELETE ON nodes BEGIN
 DELETE FROM runtime WHERE node=old.id; DELETE FROM boots WHERE node=old.id;
 DELETE FROM auth_tasks WHERE node=old.id; END;
CREATE TRIGGER IF NOT EXISTS drain_node AFTER UPDATE OF enabled ON nodes WHEN new.enabled=0 BEGIN
 UPDATE accounts SET present=0 WHERE node=new.id;
 UPDATE auth_tasks SET terminal='denied' WHERE node=new.id AND acquired='' AND terminal=''; END;
CREATE TABLE IF NOT EXISTS request_policy(id INTEGER PRIMARY KEY CHECK(id=1),data TEXT NOT NULL);
INSERT OR IGNORE INTO request_policy VALUES(1,'{"version":1,"mode":"passthrough","stripNames":true,"blockedModels":[]}');
CREATE TABLE IF NOT EXISTS policy(id INTEGER PRIMARY KEY CHECK(id=1), version INTEGER NOT NULL, strategy TEXT NOT NULL,
 sticky INTEGER NOT NULL, snapshot_ttl INTEGER NOT NULL, quota_ttl INTEGER NOT NULL);
INSERT OR IGNORE INTO policy VALUES(1,1,'earliest_expiry',1800,60,600);
CREATE TABLE IF NOT EXISTS policy_options(id INTEGER PRIMARY KEY CHECK(id=1), data TEXT NOT NULL, cleaned INTEGER DEFAULT 0);
INSERT OR IGNORE INTO policy_options(id,data) VALUES(1,'{}');
CREATE TABLE IF NOT EXISTS execution_prices(id TEXT PRIMARY KEY, hit REAL, miss REAL, output REAL);
CREATE TABLE IF NOT EXISTS api_keys(id TEXT PRIMARY KEY, name TEXT NOT NULL, prefix TEXT NOT NULL,
 hash TEXT NOT NULL UNIQUE, models TEXT NOT NULL, revoked INTEGER NOT NULL DEFAULT 0);
CREATE TABLE IF NOT EXISTS executions(
 id TEXT PRIMARY KEY, request TEXT NOT NULL UNIQUE, key_id TEXT NOT NULL, node TEXT NOT NULL, epoch INTEGER NOT NULL,
 account TEXT NOT NULL, owner INTEGER NOT NULL, model TEXT NOT NULL, created INTEGER NOT NULL, deadline INTEGER NOT NULL,
 state TEXT NOT NULL, released INTEGER, settlement TEXT NOT NULL DEFAULT 'pending', receipt TEXT, conflict INTEGER NOT NULL DEFAULT 0,
 evidence TEXT UNIQUE, credits TEXT, supplemented INTEGER,
 sticky_hash TEXT NOT NULL, sticky_ttl INTEGER NOT NULL, input_tokens INTEGER, output_tokens INTEGER);
CREATE TRIGGER IF NOT EXISTS drop_price AFTER DELETE ON executions BEGIN DELETE FROM execution_prices WHERE id=old.id; END;
CREATE INDEX IF NOT EXISTS recent_model ON executions(account,model,created DESC);
CREATE INDEX IF NOT EXISTS recent_use ON executions(account,created DESC);
CREATE INDEX IF NOT EXISTS model_cost ON executions(account,model,created DESC) WHERE settlement='confirmed' AND conflict=0;
CREATE INDEX IF NOT EXISTS pending_slots ON executions(node,account,deadline) WHERE released IS NULL;
CREATE INDEX IF NOT EXISTS reconcile_open ON executions(created) WHERE receipt IS NULL AND conflict=0;
CREATE TABLE IF NOT EXISTS archived_usage(bucket TEXT PRIMARY KEY, requests INTEGER NOT NULL, inputs INTEGER, outputs INTEGER);
CREATE INDEX IF NOT EXISTS execution_expiry ON executions(created) WHERE released IS NOT NULL AND conflict=0 AND settlement!='pending' AND evidence IS NULL;
CREATE INDEX IF NOT EXISTS log_time ON executions(created);
CREATE INDEX IF NOT EXISTS log_key ON executions(key_id,created);
CREATE INDEX IF NOT EXISTS log_model ON executions(model,created);
CREATE INDEX IF NOT EXISTS settlements ON executions(settlement);
CREATE TABLE IF NOT EXISTS idempotency(hash TEXT PRIMARY KEY, request TEXT NOT NULL, expires INTEGER NOT NULL);
CREATE INDEX IF NOT EXISTS dedup_expiry ON idempotency(expires);
CREATE TABLE IF NOT EXISTS affinity(hash TEXT PRIMARY KEY, account TEXT NOT NULL, expires INTEGER NOT NULL, created INTEGER NOT NULL);
CREATE INDEX IF NOT EXISTS affinity_expiry ON affinity(expires);
`

var opaqueID = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,128}$`)
var decimal = regexp.MustCompile(`^(0|[1-9][0-9]{0,30})(\.[0-9]{1,18})?$`)

func hashText(text string) string { h := sha256.Sum256([]byte(text)); return hex.EncodeToString(h[:]) }
func jsonText(value any) string {
	data, err := json.Marshal(value)
	if err != nil {
		panic(err)
	}
	return string(data)
}
func utc(ms int64) time.Time { return time.UnixMilli(ms).UTC() }

type problem struct {
	status        int
	code, message string
}

func (p *problem) Error() string { return p.code }
func invalid(msg string) error   { return &problem{400, "invalid_body", msg} }
func conflict(msg string) error  { return &problem{409, "conflict", msg} }
func missing(msg string) error   { return &problem{404, "not_found", msg} }
func denied() error              { return &problem{403, "forbidden", "节点身份或当前授权无效"} }
func report(w http.ResponseWriter, err error) {
	var p *problem
	if errors.As(err, &p) {
		fail(w, p.status, p.code, p.message)
		return
	}
	if errors.Is(err, sql.ErrNoRows) {
		fail(w, 404, "not_found", "记录不存在")
		return
	}
	dbError(w, err)
}

// A single SQLite connection serializes short transactions. Never hold it
// during a call to another process, nor call s.db from the callback.
func (s *server) write(r *http.Request, f func(*sql.Tx) error) error {
	tx, err := s.db.BeginTx(r.Context(), nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err = f(tx); err != nil {
		return err
	}
	return tx.Commit()
}
func (s *server) manage(w http.ResponseWriter, r *http.Request, action, node string, f func(*sql.Tx) error) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.validLocked(current(r)) {
		expired(w)
		return false
	}
	err := s.write(r, func(tx *sql.Tx) error {
		if err := f(tx); err != nil {
			return err
		}
		return record(tx, action, node, "success")
	})
	if err != nil {
		report(w, err)
		return false
	}
	return true
}
func (s *server) management(api *http.ServeMux) {
	api.HandleFunc("GET /api/v1/usage", s.usage)
	api.HandleFunc("GET /api/v1/account-capacity", s.accountCapacity)
	api.HandleFunc("/api/v1/settings/totp", s.totpSettings)
	api.HandleFunc("GET /api/v1/overview", s.overview)
	api.HandleFunc("GET /api/v1/trend", s.trend)
	api.HandleFunc("POST /api/v1/models/refresh", s.refreshModels)
	api.HandleFunc("GET /api/v1/models/catalog", s.refreshModels)
	api.HandleFunc("POST /api/v1/nodes/{id}/authorizations", s.startAuth)
	api.HandleFunc("GET /api/v1/authorizations/{id}", s.readAuth)
	api.HandleFunc("DELETE /api/v1/authorizations/{id}", s.cancelAuth)
	api.HandleFunc("GET /api/v1/accounts", s.accounts)
	api.HandleFunc("GET /api/v1/checkins", s.getCheckins)
	api.HandleFunc("POST /api/v1/checkins", s.manualCheckins)
	api.HandleFunc("PUT /api/v1/settings/checkin", s.putCheckinPlan)
	api.HandleFunc("DELETE /api/v1/accounts/{id}", s.removeAccount)
	api.HandleFunc("POST /api/v1/nodes/{id}/retire", s.retireNode)
	api.HandleFunc("PATCH /api/v1/accounts/{id}", s.toggleAccount)
	api.HandleFunc("GET /api/v1/accounts/{id}/packages", s.packages)
	api.HandleFunc("PUT /api/v1/accounts/{id}/label", s.labelAccount)
	api.HandleFunc("POST /api/v1/accounts/{id}/profile", s.syncProfile)
	api.HandleFunc("GET /api/v1/settings/requests", s.getRequestPolicy)
	api.HandleFunc("PUT /api/v1/settings/requests", s.putRequestPolicy)
	api.HandleFunc("GET /api/v1/policy", s.getPolicy)
	api.HandleFunc("PUT /api/v1/policy", s.putPolicy)
	api.HandleFunc("GET /api/v1/keys", s.keys)
	api.HandleFunc("POST /api/v1/keys", s.createKey)
	api.HandleFunc("DELETE /api/v1/keys/{id}", s.revokeKey)
	api.HandleFunc("GET /api/v1/executions", s.executions)
	api.HandleFunc("PUT /api/v1/executions/{id}/settlement", s.settle)
}
