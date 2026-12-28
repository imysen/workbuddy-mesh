package center

import (
	"database/sql"
	"errors"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"time"

	"workbuddymesh/internal/protocol"

	"golang.org/x/crypto/bcrypt"
	_ "modernc.org/sqlite"
)

const schema = `
PRAGMA busy_timeout=5000;
PRAGMA journal_mode=WAL;
CREATE TABLE IF NOT EXISTS admin_passkey(id INTEGER PRIMARY KEY CHECK(id=1), origin TEXT NOT NULL, handle BLOB NOT NULL, credential BLOB NOT NULL);
CREATE TABLE IF NOT EXISTS admin_totp(id INTEGER PRIMARY KEY CHECK(id=1), secret BLOB NOT NULL, last_step INTEGER NOT NULL);
CREATE TABLE IF NOT EXISTS admin (id INTEGER PRIMARY KEY CHECK(id=1), hash BLOB NOT NULL);
CREATE TABLE IF NOT EXISTS nodes (
 id TEXT PRIMARY KEY, name TEXT NOT NULL, ip TEXT UNIQUE NOT NULL, enabled BOOLEAN NOT NULL DEFAULT 1,
 pin TEXT UNIQUE, version TEXT NOT NULL DEFAULT '', arch TEXT NOT NULL DEFAULT '', seen INTEGER, uptime INTEGER NOT NULL DEFAULT 0,
 ssh_user TEXT NOT NULL DEFAULT 'root', ssh_port INTEGER NOT NULL DEFAULT 22, ssh_key TEXT NOT NULL DEFAULT '', ssh_enabled BOOLEAN NOT NULL DEFAULT 0
);
CREATE TABLE IF NOT EXISTS node_machine(node TEXT PRIMARY KEY, info TEXT NOT NULL);
CREATE TABLE IF NOT EXISTS node_samples(minute INTEGER NOT NULL, node TEXT NOT NULL, online INTEGER NOT NULL, PRIMARY KEY(minute,node)) WITHOUT ROWID;
CREATE TRIGGER IF NOT EXISTS remove_node_metrics AFTER DELETE ON nodes BEGIN
 DELETE FROM node_machine WHERE node=old.id;
 DELETE FROM node_samples WHERE node=old.id;
END;
CREATE TABLE IF NOT EXISTS clock_alerts(node TEXT PRIMARY KEY, offset_ms INTEGER NOT NULL);
CREATE TRIGGER IF NOT EXISTS remove_clock_alert AFTER DELETE ON nodes BEGIN DELETE FROM clock_alerts WHERE node=old.id; END;
CREATE TABLE IF NOT EXISTS audit (id INTEGER PRIMARY KEY, time INTEGER NOT NULL, action TEXT NOT NULL, node TEXT NOT NULL, result TEXT NOT NULL);
CREATE INDEX IF NOT EXISTS audit_expiry ON audit(time);
CREATE TABLE IF NOT EXISTS runtime_settings (
 id INTEGER PRIMARY KEY CHECK(id=1),
 version INTEGER NOT NULL,
 internal_url TEXT NOT NULL,
 worker_cidrs TEXT NOT NULL,
 worker_port INTEGER NOT NULL,
 manifest_url TEXT NOT NULL,
 release_url TEXT NOT NULL,
 registry_prefix TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS asset_settings (
 id INTEGER PRIMARY KEY CHECK(id=1), version INTEGER NOT NULL, mode TEXT NOT NULL, base_url TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS managed_peers(node TEXT PRIMARY KEY,ip TEXT UNIQUE NOT NULL,pub TEXT UNIQUE NOT NULL);
CREATE TABLE IF NOT EXISTS pending_install(node TEXT PRIMARY KEY, sealed BLOB NOT NULL);
CREATE TRIGGER IF NOT EXISTS forget_install_on_bind AFTER UPDATE OF pin ON nodes WHEN new.pin IS NOT NULL BEGIN
 DELETE FROM pending_install WHERE node=new.id;
END;
CREATE TRIGGER IF NOT EXISTS forget_install_on_delete AFTER DELETE ON nodes BEGIN
 DELETE FROM pending_install WHERE node=old.id;
END;
CREATE TABLE IF NOT EXISTS balance_history(at INTEGER PRIMARY KEY, balance TEXT, unknown INTEGER NOT NULL);
CREATE TABLE IF NOT EXISTS credit_changes(at INTEGER NOT NULL, income TEXT NOT NULL);
CREATE INDEX IF NOT EXISTS credit_changes_time ON credit_changes(at);
CREATE TABLE IF NOT EXISTS releases (
 version TEXT PRIMARY KEY,
 active INTEGER NOT NULL DEFAULT 0,
 published_at TEXT NOT NULL DEFAULT '',
 manifest_json TEXT NOT NULL,
 synced_at INTEGER NOT NULL
);
-- Preserve the previously selected manifest when migrating from release history.
DELETE FROM releases WHERE active<>1 OR rowid NOT IN (
 SELECT rowid FROM releases WHERE active=1 ORDER BY synced_at DESC, rowid DESC LIMIT 1
);`

func openDB(dir string) (*sql.DB, error) {
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, err
	}
	db, err := sql.Open("sqlite", filepath.Join(dir, "mesh.db"))
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	if _, err = db.Exec(schema + businessSchema); err != nil {
		db.Close()
		return nil, err
	}
	var hasRemark bool
	if err = db.QueryRow(`SELECT EXISTS(SELECT 1 FROM pragma_table_info('nodes') WHERE name='remark')`).Scan(&hasRemark); err == nil && !hasRemark {
		_, err = db.Exec(`ALTER TABLE nodes ADD COLUMN remark TEXT NOT NULL DEFAULT ''`)
	}
	if err != nil {
		db.Close()
		return nil, err
	}
	var hasProtocol bool
	if err = db.QueryRow(`SELECT EXISTS(SELECT 1 FROM pragma_table_info('nodes') WHERE name='protocol')`).Scan(&hasProtocol); err == nil && !hasProtocol {
		_, err = db.Exec(`ALTER TABLE nodes ADD COLUMN protocol INTEGER NOT NULL DEFAULT 1`)
	}
	if err != nil {
		db.Close()
		return nil, err
	}
	if err = migrateRequestSize(db); err != nil {
		db.Close()
		return nil, err
	}
	return db, nil
}

// Older Centers persisted their fixed 4 MiB default on every policy save.
// Migrate it once, atomically with the Worker capability column. A subsequent
// explicit choice of 4 (or any other positive limit) must survive restarts.
func migrateRequestSize(db *sql.DB) error {
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var migrated bool
	if err := tx.QueryRow(`SELECT EXISTS(SELECT 1 FROM pragma_table_info('nodes') WHERE name='large_requests')`).Scan(&migrated); err != nil || migrated {
		return err
	}
	if _, err := tx.Exec(`ALTER TABLE nodes ADD COLUMN large_requests INTEGER NOT NULL DEFAULT 0;
UPDATE policy_options SET data=json_remove(data,'$.bodyMiB') WHERE json_extract(data,'$.bodyMiB')=4;`); err != nil {
		return err
	}
	return tx.Commit()
}

func InitAdmin(dir string, password []byte) error {
	db, err := openDB(dir)
	if err != nil {
		return err
	}
	defer db.Close()
	return insertAdmin(db, password, false)
}

// Never reset an existing admin when a container is recreated with an old environment.
func bootstrapAdmin(db *sql.DB) error {
	password := []byte(os.Getenv("MESH_ADMIN_PASSWORD"))
	if len(password) == 0 {
		return nil
	}
	defer clear(password)
	if err := os.Unsetenv("MESH_ADMIN_PASSWORD"); err != nil {
		return err
	}
	var initialized bool
	if err := db.QueryRow(`SELECT EXISTS (SELECT 1 FROM admin WHERE id=1)`).Scan(&initialized); err != nil {
		return err
	}
	if initialized {
		return nil
	}
	return insertAdmin(db, password, true)
}

func insertAdmin(db *sql.DB, password []byte, allowExisting bool) error {
	if len(password) < 12 || len(password) > 72 {
		return errors.New("管理员密码须为 12–72 字节")
	}
	hash, err := bcrypt.GenerateFromPassword(password, 12)
	if err != nil {
		return err
	}
	res, err := db.Exec(`INSERT OR IGNORE INTO admin VALUES (1,?)`, hash)
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil {
		return err
	} else if n == 0 && !allowExisting {
		return errors.New("管理员已经初始化，不能覆盖")
	}
	return nil
}

type sshOptions struct {
	User         string `json:"user"`
	Port         int    `json:"port"`
	HostKey      string `json:"hostKeySha256"`
	KeyAvailable bool   `json:"keyAvailable"`
	Enabled      bool   `json:"enabled"`
}
type node struct {
	Machine       *protocol.Machine `json:"machine,omitempty"`
	SLA           *nodeSLA          `json:"sla,omitempty"`
	Managed       bool              `json:"managed"`
	ID            string            `json:"nodeId"`
	Name          string            `json:"name"`
	Remark        string            `json:"remark,omitempty"`
	IP            string            `json:"wireGuardIp"`
	Enabled       bool              `json:"isEnabled"`
	State         string            `json:"state"`
	Pin           string            `json:"certificateSha256"`
	Version       string            `json:"version"`
	Protocol      int               `json:"protocol"`
	VersionIssue  string            `json:"versionIssue,omitempty"`
	TargetRelease string            `json:"targetRelease,omitempty"`
	TargetVersion string            `json:"targetVersion,omitempty"`
	UpdateState   string            `json:"updateState,omitempty"`
	Arch          string            `json:"arch"`
	Seen          *time.Time        `json:"lastSeenAt"`
	Skew          *int64            `json:"clockOffsetMs,omitempty"`
	Uptime        int64             `json:"uptimeSeconds"`
	SSH           sshOptions        `json:"ssh"`
}

const nodeSQL = `SELECT id,name,remark,ip,enabled,coalesce(pin,''),version,protocol,arch,seen,uptime,ssh_user,ssh_port,ssh_key,ssh_enabled,EXISTS(SELECT 1 FROM managed_peers WHERE node=nodes.id),(SELECT offset_ms FROM clock_alerts WHERE node=nodes.id) FROM nodes `
const nodeByIDSQL = nodeSQL + `WHERE id=?`
const listNodesSQL = nodeSQL + `ORDER BY rowid`

func (s *server) scan(row interface{ Scan(...any) error }) (node, error) {
	var n node
	var seen sql.NullInt64
	err := row.Scan(&n.ID, &n.Name, &n.Remark, &n.IP, &n.Enabled, &n.Pin, &n.Version, &n.Protocol, &n.Arch, &seen, &n.Uptime, &n.SSH.User, &n.SSH.Port, &n.SSH.HostKey, &n.SSH.Enabled, &n.Managed, &n.Skew)
	if err != nil {
		return n, err
	}
	if seen.Valid {
		t := time.Unix(seen.Int64, 0).UTC()
		n.Seen = &t
	}
	if n.Seen != nil {
		n.VersionIssue = workerIssue(n.Version, n.Protocol)
	}
	switch {
	case !n.Enabled:
		n.State = "disabled"
	case n.Skew != nil:
		n.State = "clock_skew"
	case n.VersionIssue != "":
		n.State = n.VersionIssue
	case n.Pin == "":
		n.State = "pending"
	case n.Seen == nil || time.Since(*n.Seen) > 50*time.Second || time.Until(*n.Seen) > time.Second || !s.allowed(n.IP):
		n.State = "offline"
	default:
		n.State = "online"
	}
	keyPath := s.nodeKey(n)
	if fi, err := os.Lstat(keyPath); err == nil && fi.Mode().IsRegular() && fi.Size() > 0 && fi.Size() <= 64<<10 {
		if key, err := os.Open(keyPath); err == nil {
			n.SSH.KeyAvailable = true
			key.Close()
		}
	}
	return n, nil
}
func (s *server) getNode(id string) (node, error) {
	return s.scan(s.db.QueryRow(nodeByIDSQL, id))
}
func (s *server) nodes(w http.ResponseWriter, r *http.Request) {
	active, err := s.loadStoredRelease()
	if err != nil {
		dbError(w, err)
		return
	}
	rows, err := s.db.Query(listNodesSQL)
	if err != nil {
		dbError(w, err)
		return
	}
	defer rows.Close()
	out := []node{}
	for rows.Next() {
		n, err := s.scan(rows)
		if err != nil {
			dbError(w, err)
			return
		}
		n.compareWorker(active)
		out = append(out, n)
	}
	if err = rows.Err(); err != nil {
		dbError(w, err)
		return
	}
	if err := s.nodeMetrics(r.Context(), out, time.Now()); err != nil {
		dbError(w, err)
		return
	}
	respond(w, 200, out)
}

type entry struct {
	Time   time.Time `json:"time"`
	Action string    `json:"action"`
	Node   string    `json:"nodeId"`
	Result string    `json:"result"`
}
type executor interface {
	Exec(string, ...any) (sql.Result, error)
}

func record(db executor, action, id, result string) error {
	_, err := db.Exec(`INSERT INTO audit(time,action,node,result) VALUES(?,?,?,?)`, time.Now().Unix(), action, id, result)
	return err
}
func (s *server) audit(action, id, result string) {
	if err := record(s.db, action, id, result); err != nil {
		log.Print("无法写入审计记录")
	}
}
func (s *server) history(w http.ResponseWriter, r *http.Request) {
	rows, err := s.db.Query(`SELECT time,action,node,result FROM audit ORDER BY id DESC LIMIT 200`)
	if err != nil {
		dbError(w, err)
		return
	}
	defer rows.Close()
	out := []entry{}
	for rows.Next() {
		var v entry
		var ts int64
		if err = rows.Scan(&ts, &v.Action, &v.Node, &v.Result); err != nil {
			dbError(w, err)
			return
		}
		v.Time = time.Unix(ts, 0).UTC()
		out = append(out, v)
	}
	if err = rows.Err(); err != nil {
		dbError(w, err)
		return
	}
	respond(w, 200, out)
}
