package center

import (
	"database/sql"
	"encoding/json"
	"math/big"
	"time"

	p "workbuddymesh/internal/protocol"
)

// Compare only consecutive complete quota observations for one owner. Pool
// membership and scheduler availability are deliberately not inputs to income.
func observedBalance(a p.Account) *big.Rat {
	if a.QuotaObservedAt == nil || a.Packages == nil {
		return nil
	}
	var balance big.Rat
	for _, b := range a.Packages {
		if b.ExpiresAt != nil && !b.ExpiresAt.After(*a.QuotaObservedAt) {
			continue
		}
		if b.RemainingCredits == nil || !addAmount(&balance, *b.RemainingCredits) {
			return nil
		}
	}
	return &balance
}

func recordCreditChange(tx *sql.Tx, previous string, current p.Account) error {
	var old p.Account
	if err := json.Unmarshal([]byte(previous), &old); err != nil {
		return err
	}
	before, after := observedBalance(old), observedBalance(current)
	if before == nil || after == nil || old.OwnerEpoch != current.OwnerEpoch || !current.QuotaObservedAt.After(*old.QuotaObservedAt) {
		return nil
	}
	delta := after.Sub(after, before)
	if delta.Sign() < 0 {
		delta.SetInt64(0)
	}
	// Zero is an observation, unlike an interval with no comparable balances.
	_, err := tx.Exec(`INSERT INTO credit_changes(at,income) VALUES(?,?)`, current.QuotaObservedAt.UnixMilli(), amount(delta))
	return err
}

type flowAmounts struct {
	Income          *string `json:"income"`
	Expense         string  `json:"expense"`
	Net             *string `json:"net"`
	received, spent big.Rat
}

type flowPoint struct {
	At time.Time `json:"at"`
	flowAmounts
}

type creditFlow struct {
	Points []flowPoint `json:"points"`
	Total  flowAmounts `json:"total"`
	step   time.Duration
}

func newFlow(now time.Time, weekly bool) *creditFlow {
	size, step := 24, time.Hour
	end := now.UTC().Truncate(step)
	if weekly {
		size, step = 7, 24*time.Hour
		local := now.In(time.FixedZone("CST", 8*3600))
		end = time.Date(local.Year(), local.Month(), local.Day(), 0, 0, 0, 0, local.Location())
	}
	flow := &creditFlow{Points: make([]flowPoint, size), step: step}
	for i := range flow.Points {
		flow.Points[i].At = end.Add(time.Duration(i-size+1) * step)
	}
	return flow
}

func (f *creditFlow) addCost(at int64, v *big.Rat) {
	if at < f.Points[0].At.UnixMilli() {
		return
	}
	point := &f.Points[(at-f.Points[0].At.UnixMilli())/f.step.Milliseconds()]
	point.spent.Add(&point.spent, v)
}

func (f *creditFlow) loadIncome(db *sql.DB, now time.Time) error {
	start := f.Points[0].At.UnixMilli()
	rows, err := db.Query(`SELECT (at-?)/?,income,count(*) FROM credit_changes WHERE at BETWEEN ? AND ? GROUP BY 1,income`, start, f.step.Milliseconds(), start, now.UnixMilli())
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var i int
		var income string
		var n int64
		if err := rows.Scan(&i, &income, &n); err != nil {
			return err
		}
		v, ok := new(big.Rat).SetString(income)
		if !ok {
			return invalid("积分收支记录无效")
		}
		point := &f.Points[i]
		point.received.Add(&point.received, v.Mul(v, big.NewRat(n, 1)))
		value := amount(&point.received)
		point.Income = &value
	}
	if err := rows.Err(); err != nil {
		return err
	}
	for i := range f.Points {
		point := &f.Points[i]
		point.Expense = amount(&point.spent)
		f.Total.spent.Add(&f.Total.spent, &point.spent)
		if point.Income != nil {
			net := amount(new(big.Rat).Sub(&point.received, &point.spent))
			point.Net = &net
			f.Total.received.Add(&f.Total.received, &point.received)
			income := amount(&f.Total.received)
			f.Total.Income = &income
		}
	}
	f.Total.Expense = amount(&f.Total.spent)
	if f.Total.Income != nil {
		net := amount(new(big.Rat).Sub(&f.Total.received, &f.Total.spent))
		f.Total.Net = &net
	}
	return nil
}
