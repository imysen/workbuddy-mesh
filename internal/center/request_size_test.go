package center

import (
	"database/sql"
	"math"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	p "workbuddymesh/internal/protocol"
)

func TestBodyPolicyUpgrade(t *testing.T) {
	for _, old := range []int64{1, 2, 3, 4} {
		dir := t.TempDir()
		db, err := sql.Open("sqlite", filepath.Join(dir, "mesh.db"))
		if err != nil {
			t.Fatal(err)
		}
		if _, err := db.Exec(schema + businessSchema); err != nil {
			t.Fatal(err)
		}
		if _, err := db.Exec(`UPDATE policy_options SET data=json_object('bodyMiB',?,'creditFloor',7)`, old); err != nil {
			t.Fatal(err)
		}
		db.Close()
		want := old
		if old == 4 {
			want = 0
		}
		for _, size := range []int64{want, 4} {
			db, err = openDB(dir)
			if err != nil {
				t.Fatal(err)
			}
			pol, err := readPolicy(db)
			if err != nil || pol.Advanced.BodyMB != size || pol.Advanced.Floor != 7 {
				t.Fatalf("old=%d want=%d got=%+v err=%v", old, size, pol.Advanced, err)
			}
			pol.Advanced.BodyMB = 4
			if _, err = db.Exec("UPDATE policy_options SET data=?", jsonText(pol.Advanced)); err != nil {
				t.Fatal(err)
			}
			db.Close()
		}
	}
}

func TestInferenceBodyPolicy(t *testing.T) {
	s := fixture(t)
	key := "mesh-" + token()
	runSQL(t, s, "UPDATE api_keys SET hash=?", hashText(key))
	for _, size := range []int64{-1, 0, 64, math.MaxInt64 >> 20, (math.MaxInt64 >> 20) + 1} {
		o := defaultOptions()
		o.BodyMB = size
		if (o.validate() == nil) != (size >= 0 && size <= math.MaxInt64>>20) {
			t.Fatalf("invalid limit validation: %d", size)
		}
	}
	// A valid request without a Worker gets to reservation (503). Test both
	// fixed-length and unknown-length bodies, without contacting a provider.
	check := func(path, body string, chunked bool, want int, msg string) {
		t.Helper()
		r := httptest.NewRequest("POST", "/v1/"+path, strings.NewReader(body))
		r.Header.Set("Authorization", "Bearer "+key)
		r.Header.Set("Content-Type", "application/json")
		if chunked {
			r.ContentLength = -1
			r.TransferEncoding = []string{"chunked"}
		}
		w := httptest.NewRecorder()
		s.infer(w, r)
		if w.Code != want || !strings.Contains(w.Body.String(), msg) {
			t.Fatalf("got %d %s", w.Code, w.Body.String())
		}
	}
	const chat = `{"model":"m","messages":[{"role":"user","content":"`
	const end = `"}],"stream":true,"stream_options":{"include_usage":true},"reasoning_effort":"high"}`
	check("chat/completions", chat+strings.Repeat("x", 5213441-len(chat)-len(end))+end, false, 503, "unavailable")
	check("responses", `{"model":"m","instructions":"system","input":"`+strings.Repeat("x", 5<<20)+`"}`, true, 503, "unavailable")
	runSQL(t, s, `UPDATE policy_options SET data='{"bodyMiB":1}'`)
	const short = `{"model":"m","input":"`
	body := short + strings.Repeat("x", (1<<20)-len(short)-2) + `"}`
	check("responses", body, false, 503, "unavailable")
	check("responses", body+" ", true, 413, "1 MiB")
	runSQL(t, s, `UPDATE request_policy SET data='{"version":2,"mode":"append","prompt":"more","blockedModels":[]}'`)
	check("responses", body, false, 413, "提示词")
}

func TestLargeRequestRollingUpgrade(t *testing.T) {
	s := fixture(t)
	now := time.Now().UTC()
	for _, id := range []string{"west", "east"} {
		a := p.Account{AccountRef: id, OwnerEpoch: 1, State: "ready", Capacity: 1, Models: []string{"m"}, QuotaObservedAt: &now, Packages: []p.Package{quotaBatch("batch", "1", nil)}}
		runSQL(t, s, `INSERT INTO accounts(ref,node,tag,owner,epoch,lease,present,generated,info) VALUES(?,?,?,1,1,?,1,?,?)`, id, id, id, now.Add(time.Minute).UnixMilli(), now.UnixMilli(), jsonText(a))
	}
	r := httptest.NewRequest("POST", "/", nil)
	in := p.ExecutionRequest{RequestID: "req", ExecutionID: "exec", Payload: make([]byte, legacyWorkerBytes+1)}
	if _, err := s.reserve(r, "client", "m", &in); err == nil || err.Error() != "worker_upgrade_required" {
		t.Fatalf("missing upgrade hint: %v", err)
	}
	runSQL(t, s, `UPDATE nodes SET large_requests=1 WHERE id='east'`)
	if n, err := s.reserve(r, "client", "m", &in); err != nil || n.ID != "east" {
		t.Fatalf("large request went to %s: %v", n.ID, err)
	}
	in = p.ExecutionRequest{RequestID: "req2", ExecutionID: "exec2", Payload: in.Payload[:legacyWorkerBytes]}
	if n, err := s.reserve(r, "client", "m", &in); err != nil || n.ID != "west" {
		t.Fatalf("legacy request went to %s: %v", n.ID, err)
	}
}
