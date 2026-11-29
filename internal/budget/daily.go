package budget

import (
	"context"
	"database/sql"
	"fmt"
	"sync"
	"time"
)

// DailyMeter is a durable per-holder budget for one UTC day (tokens, and
// optionally USD), stored in SQLite. Reservations are guarded UPDATEs, so
// concurrent callers cannot exceed the caps. Missing or invalid usage blocks
// the holder until the next day.
type DailyMeter struct {
	db         *sql.DB
	holder     string
	maxTokens  int64
	maxCostUSD float64 // 0: no USD cap
	now        func() time.Time
}

var dailyColumns = []struct{ column, ddl string }{
	{"used_cost", `ALTER TABLE llm_budget_daily ADD COLUMN used_cost REAL NOT NULL DEFAULT 0`},
	{"reserved_cost", `ALTER TABLE llm_budget_daily ADD COLUMN reserved_cost REAL NOT NULL DEFAULT 0`},
}

// NewDailyMeter creates the table if needed and charges reservations left
// outstanding by an interrupted process in full.
func NewDailyMeter(db *sql.DB, holder string, maxTokens int64, maxCostUSD float64) (*DailyMeter, error) {
	if maxTokens <= 0 {
		return nil, fmt.Errorf("%w: daily token budget must be positive", ErrInvalid)
	}
	if err := (Prices{Input: maxCostUSD}).Validate(); err != nil {
		return nil, fmt.Errorf("%w: daily USD budget must be finite and non-negative", ErrInvalid)
	}
	if _, err := db.Exec(`CREATE TABLE IF NOT EXISTS llm_budget_daily (
		holder TEXT NOT NULL,
		day TEXT NOT NULL,
		used_tokens INTEGER NOT NULL DEFAULT 0,
		reserved_tokens INTEGER NOT NULL DEFAULT 0,
		blocked INTEGER NOT NULL DEFAULT 0,
		PRIMARY KEY (holder, day)
	)`); err != nil {
		return nil, err
	}
	for _, c := range dailyColumns {
		var n int
		if err := db.QueryRow(`SELECT COUNT(*) FROM pragma_table_info('llm_budget_daily') WHERE name = ?`, c.column).Scan(&n); err != nil {
			return nil, err
		}
		if n == 0 {
			if _, err := db.Exec(c.ddl); err != nil {
				return nil, err
			}
		}
	}
	if _, err := db.Exec(`UPDATE llm_budget_daily SET used_tokens = used_tokens + reserved_tokens, used_cost = used_cost + reserved_cost,
		reserved_tokens = 0, reserved_cost = 0 WHERE holder = ? AND (reserved_tokens != 0 OR reserved_cost != 0)`, holder); err != nil {
		return nil, err
	}
	return &DailyMeter{db: db, holder: holder, maxTokens: maxTokens, maxCostUSD: maxCostUSD, now: time.Now}, nil
}

func (m *DailyMeter) day() string { return m.now().UTC().Format("2006-01-02") }

// Used returns today's charged and reserved tokens and whether the holder
// is blocked.
func (m *DailyMeter) Used(ctx context.Context) (used, reserved int64, blocked bool, err error) {
	var b int
	err = m.db.QueryRowContext(ctx, `SELECT used_tokens, reserved_tokens, blocked FROM llm_budget_daily WHERE holder = ? AND day = ?`,
		m.holder, m.day()).Scan(&used, &reserved, &b)
	if err == sql.ErrNoRows {
		return 0, 0, false, nil
	}
	return used, reserved, b != 0, err
}

// UsedCost returns today's charged USD.
func (m *DailyMeter) UsedCost(ctx context.Context) (float64, error) {
	var c float64
	err := m.db.QueryRowContext(ctx, `SELECT used_cost FROM llm_budget_daily WHERE holder = ? AND day = ?`, m.holder, m.day()).Scan(&c)
	if err == sql.ErrNoRows {
		return 0, nil
	}
	return c, err
}

// Reserve reserves without prices (token cap only). Under a USD cap an
// unpriced request cannot be bounded and is refused.
func (m *DailyMeter) Reserve(ctx context.Context, b Bound) (Ticket, error) {
	return m.reserve(ctx, b, Prices{}, false)
}

// Priced returns a view of the meter that also charges USD at p. Prices
// that are invalid are rejected at reservation time.
func (m *DailyMeter) Priced(p Prices, known bool) Meter {
	return pricedDaily{m: m, p: p, known: known}
}

type pricedDaily struct {
	m     *DailyMeter
	p     Prices
	known bool
}

func (v pricedDaily) Reserve(ctx context.Context, b Bound) (Ticket, error) {
	return v.m.reserve(ctx, b, v.p, v.known)
}

func (m *DailyMeter) reserve(ctx context.Context, b Bound, p Prices, priced bool) (Ticket, error) {
	if b.InputTokens < 0 || b.OutputTokens <= 0 {
		return nil, ErrInvalid
	}
	var cost float64
	switch {
	case priced:
		if err := p.Validate(); err != nil {
			return nil, err
		}
		cost = p.Cost(b.InputTokens, b.OutputTokens)
	case m.maxCostUSD > 0:
		return nil, fmt.Errorf("%w: the model's prices are unknown under a daily USD cap", ErrUndeterminable)
	}
	tokens := b.InputTokens + b.OutputTokens
	day := m.day()
	if _, err := m.db.ExecContext(ctx, `INSERT OR IGNORE INTO llm_budget_daily (holder, day) VALUES (?, ?)`, m.holder, day); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrUndeterminable, err)
	}
	res, err := m.db.ExecContext(ctx, `UPDATE llm_budget_daily SET reserved_tokens = reserved_tokens + ?, reserved_cost = reserved_cost + ?
		WHERE holder = ? AND day = ? AND blocked = 0 AND used_tokens + reserved_tokens + ? <= ?
		AND (? <= 0 OR used_cost + reserved_cost + ? <= ?)`,
		tokens, cost, m.holder, day, tokens, m.maxTokens, m.maxCostUSD, cost, m.maxCostUSD)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrUndeterminable, err)
	}
	if n, _ := res.RowsAffected(); n != 1 {
		if _, _, blocked, err := m.Used(ctx); err == nil && blocked {
			return nil, ErrUndeterminable
		}
		return nil, ErrExhausted
	}
	return &dailyTicket{m: m, day: day, tokens: tokens, cost: cost, bound: b, p: p}, nil
}

type dailyTicket struct {
	m      *DailyMeter
	day    string
	tokens int64
	cost   float64
	bound  Bound
	p      Prices
	once   sync.Once
}

func (t *dailyTicket) Settle(o Outcome, u Usage) error {
	err := fmt.Errorf("budget: ticket settled twice")
	t.once.Do(func() {
		charge, chargeCost, block := t.tokens, t.cost, 0
		switch {
		case o == NotSent:
			charge, chargeCost = 0, 0
		case o == Failed:
		case !u.Known || u.Validate() != nil:
			block = 1
		case u.InputTokens > t.bound.InputTokens || u.OutputTokens > t.bound.OutputTokens:
			charge, chargeCost, block = u.InputTokens+u.OutputTokens, t.p.Cost(u.InputTokens, u.OutputTokens), 1
		default:
			charge, chargeCost = u.InputTokens+u.OutputTokens, t.p.Cost(u.InputTokens, u.OutputTokens)
		}
		var res sql.Result
		res, err = t.m.db.Exec(`UPDATE llm_budget_daily SET reserved_tokens = reserved_tokens - ?, reserved_cost = MAX(0, reserved_cost - ?),
			used_tokens = used_tokens + ?, used_cost = used_cost + ?, blocked = MAX(blocked, ?)
			WHERE holder = ? AND day = ? AND reserved_tokens >= ?`, t.tokens, t.cost, charge, chargeCost, block, t.m.holder, t.day, t.tokens)
		if err == nil {
			if n, _ := res.RowsAffected(); n != 1 {
				err = fmt.Errorf("budget: reservation of %d tokens is no longer held", t.tokens)
			}
		}
	})
	return err
}
