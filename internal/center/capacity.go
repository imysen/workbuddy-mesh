package center

import (
	"database/sql"
	"net/http"
	"time"
)

type capacityView struct {
	Limit   int            `json:"limit"`
	Action  string         `json:"action"`
	Counts  map[string]int `json:"counts"`
	Pending map[string]int `json:"pending"`
}

const pendingNew = `target='' AND terminal='' AND acquired='' AND expires>?`

func (s *server) accountCapacity(w http.ResponseWriter, r *http.Request) {
	var out capacityView
	err := s.write(r, func(tx *sql.Tx) error {
		pol, err := readPolicy(tx)
		if err != nil {
			return err
		}
		out = capacityView{pol.Advanced.AccountLimit, pol.Advanced.LimitAction, map[string]int{}, map[string]int{}}
		rows, err := tx.Query(`SELECT id,(SELECT count(*) FROM accounts WHERE node=n.id),(SELECT count(*) FROM auth_tasks WHERE node=n.id AND `+pendingNew+`) FROM nodes n`, time.Now().UnixMilli())
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var id string
			var count, pending int
			if err := rows.Scan(&id, &count, &pending); err != nil {
				return err
			}
			out.Counts[id] = count
			out.Pending[id] = pending
		}
		return rows.Err()
	})
	if err != nil {
		report(w, err)
		return
	}
	respond(w, 200, out)
}

// Reserve a slot while issuing the QR. Recheck the committed count when claiming,
// in case the policy changed while the user was scanning it.
func checkAccountLimit(tx *sql.Tx, node string, reserve bool, now time.Time) error {
	pol, err := readPolicy(tx)
	if err != nil {
		return err
	}
	opt := pol.Advanced
	if opt.AccountLimit == 0 || opt.LimitAction != "block" {
		return nil
	}
	var count int
	if err = tx.QueryRow(`SELECT (SELECT count(*) FROM accounts WHERE node=?) + (SELECT count(*) FROM auth_tasks WHERE ? AND node=? AND `+pendingNew+`)`, node, reserve, node, now.UnixMilli()).Scan(&count); err != nil {
		return err
	}
	if count >= opt.AccountLimit {
		return conflict("该节点账号名额已满（含待扫码任务），可重新授权已有账号或选择其他节点")
	}
	return nil
}
