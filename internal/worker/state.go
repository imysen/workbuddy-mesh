package worker

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"time"

	_ "modernc.org/sqlite"
	"workbuddymesh/internal/protocol"
)

// 数据库仅有一个长连接，持有本地目录的独占锁。每次进入 sent 前提交一笔 FULL 持久化写入。
const stateSchema = `
PRAGMA locking_mode=EXCLUSIVE;
PRAGMA synchronous=FULL;
PRAGMA journal_mode=WAL;
BEGIN EXCLUSIVE;
CREATE TABLE IF NOT EXISTS vault(id INTEGER PRIMARY KEY, data BLOB NOT NULL);
CREATE TABLE IF NOT EXISTS executions(
 id TEXT PRIMARY KEY, fingerprint TEXT NOT NULL, expires INTEGER NOT NULL,
 progress BLOB NOT NULL, actual TEXT NOT NULL DEFAULT '', receipt BLOB, acknowledged INTEGER NOT NULL DEFAULT 0,
 retry_at INTEGER NOT NULL DEFAULT 0);
CREATE INDEX IF NOT EXISTS to_upload ON executions(acknowledged,retry_at) WHERE receipt IS NOT NULL;
COMMIT;`

const leaseMargin = 5 * time.Second

// Maintenance jobs remain serialized per account. Only changing the credential
// or its owner requires exclusive access against inference.
type maintenanceMode uint8

const (
	maintenanceIdle maintenanceMode = iota
	maintenanceShared
	maintenanceExclusive
)

type localAccount struct {
	Ref            string
	Owner          int64
	Tag            string
	Secret         credential
	State          string
	Models         []string
	Packages       []protocol.Package
	Observed       *time.Time
	RetryAt        time.Time
	RefreshStarted bool
	CheckScope     string
	ReviewResult   string `json:"reviewResult,omitempty"`
	Limited        map[string]time.Time
	LimitInfo      map[string]protocol.LimitInfo `json:",omitempty"`
	NeedsBalance   bool
	CheckedDay     string `json:",omitempty"`
	UncertainDay   string `json:",omitempty"`
	Failures       int
	Queues         int
	Limits         map[string]int // legacy vault field
	BlockHits      map[string]int `json:"blockHits,omitempty"`
	// 只在当前进程有效。重启绝不借用旧租约。
	lease          time.Time
	inFlight       int
	maintenance    maintenanceMode
	balanceSeq     uint64 // successful chats since startup, guarded by engine.mu
	checked        time.Time
	profileChecked time.Time
}

type authorization struct {
	Request  protocol.AuthorizationRequest
	Progress protocol.AuthorizationProgress
	starting bool
	nextPoll time.Time
	Opaque   []byte
	Pending  *credential
	Tag      string
}
type privateState struct {
	Epoch       int64
	PendingBoot string
	Accounts    map[string]*localAccount
	Tasks       map[string]*authorization
}
type engine struct {
	publishMu       sync.Mutex
	manualMu        sync.Mutex
	mu              sync.Mutex // 只在内存及短事务期间持有，禁止带锁发网络请求。
	svc             *service
	db              *sql.DB
	seal            cipher.AEAD
	state           privateState
	identityKey     []byte // 仅通过已认证的 mTLS 会话领取，不落盘
	lastClock       time.Time
	bootID          string
	session         bool
	enabled         bool
	sequence        int64
	total           int
	accountCapacity int
	reportNames     bool
	reportReview    bool
	reportLimits    bool
	emptySeconds    *int
	broken          bool
	adapter         officialAdapter
	updates         chan struct{}
	receipts        chan struct{}
}

func newEngine(s *service, pair tls.Certificate) (*engine, error) {
	key, ok := pair.PrivateKey.(ed25519.PrivateKey)
	if !ok {
		return nil, errors.New("节点私钥类型不支持")
	}
	digest := sha256.Sum256(append([]byte("mesh/worker/vault/v1\x00"), key.Seed()...))
	block, err := aes.NewCipher(digest[:])
	if err != nil {
		return nil, err
	}
	seal, err := cipher.NewGCMWithRandomNonce(block)
	if err != nil {
		return nil, err
	}
	file := filepath.Join(s.cfg.StateDir, "worker.db")
	db, err := sql.Open("sqlite", file)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)
	complete := false
	defer func() {
		if !complete {
			db.Close()
		}
	}()
	if _, err = db.Exec(stateSchema); err != nil {
		return nil, errors.New("打开节点状态失败，请检查目录权限和其他运行实例")
	}
	if err = os.Chmod(file, 0600); err != nil {
		return nil, err
	}
	var nonce [24]byte
	rand.Read(nonce[:])
	e := &engine{svc: s, db: db, seal: seal, bootID: hex.EncodeToString(nonce[:]),
		state:   privateState{Accounts: map[string]*localAccount{}, Tasks: map[string]*authorization{}},
		adapter: official,
		updates: make(chan struct{}, 1), receipts: make(chan struct{}, 1)}
	var data []byte
	err = db.QueryRow(`SELECT data FROM vault WHERE id=1`).Scan(&data)
	if err == nil {
		plain, openErr := seal.Open(nil, nil, data, e.aad())
		if openErr != nil || json.Unmarshal(plain, &e.state) != nil || e.state.Accounts == nil || e.state.Tasks == nil {
			return nil, errors.New("节点状态损坏或身份不匹配")
		}
	} else if !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	for _, a := range e.state.Accounts {
		// 刷新令牌可能已轮换，崩溃后不得用旧凭据重试刷新。
		if a.RefreshStarted {
			a.State = "refresh_unknown"
			a.RefreshStarted = false
		}
	}
	if e.state.PendingBoot == "" {
		e.state.PendingBoot = e.bootID
	}
	if err = e.saveLocked(); err != nil {
		return nil, err
	}
	if err = e.recoverExecutions(); err != nil {
		return nil, err
	}
	complete = true
	return e, nil
}

func (e *engine) aad() []byte {
	return []byte("mesh/v1/" + e.svc.cfg.NodeID + "/" + e.svc.cfg.CenterCertificateSHA256)
}
func (e *engine) saveLocked() error {
	if e.broken {
		return errors.New("本地状态不可用")
	}
	plain, err := json.Marshal(e.state)
	if err == nil {
		encrypted := e.seal.Seal(nil, nil, plain, e.aad())
		_, err = e.db.Exec(`INSERT OR REPLACE INTO vault(id,data) VALUES(1,?)`, encrypted)
	}
	if err != nil {
		e.broken = true
	}
	return err
}
func signal(ch chan struct{}) {
	select {
	case ch <- struct{}{}:
	default:
	}
}

// Compare elapsed wall and monotonic time before touching an authorization.
// A step invalidates every local lease until a fresh center session is established.
func (e *engine) activeLocked() bool {
	now := time.Now()
	if !e.lastClock.IsZero() && (now.UTC().Sub(e.lastClock.UTC())-now.Sub(e.lastClock)).Abs() > 5*time.Second {
		e.enabled = false
		for _, a := range e.state.Accounts {
			a.lease = time.Time{}
		}
	}
	e.lastClock = now
	return e.session && e.enabled && !e.broken
}
func (a *localAccount) leased(now time.Time) bool { return a.lease.After(now.Add(leaseMargin)) }
func (e *engine) close()                          { e.db.Close() }
func (e *engine) serve(ctx context.Context) {
	var wg sync.WaitGroup
	wg.Go(func() { e.syncLoop(ctx) })
	wg.Go(func() { e.deliveryLoop(ctx) })
	wg.Wait()
}
