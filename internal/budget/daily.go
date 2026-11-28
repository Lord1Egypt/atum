package budget

import (
	"context"
	"database/sql"
	"fmt"
	"sync"
	"time"
)

// DailyMeter is a durable per-holder token budget for one UTC day, stored
// in SQLite. Reservations are guarded UPDATEs, so concurrent callers cannot
// exceed the cap. Missing usage blocks the holder until the next day.
type DailyMeter struct {
	db        *sql.DB
	holder    string
	maxTokens int64
	now       func() time.Time
}

// NewDailyMeter creates the table if needed and charges reservations left
// outstanding by an interrupted process in full.
func NewDailyMeter(db *sql.DB, holder string, maxTokens int64) (*DailyMeter, error) {
	if maxTokens <= 0 {
		return nil, fmt.Errorf("%w: daily token budget must be positive", ErrInvalid)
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
	if _, err := db.Exec(`UPDATE llm_budget_daily SET used_tokens = used_tokens + reserved_tokens, reserved_tokens = 0
		WHERE holder = ? AND reserved_tokens != 0`, holder); err != nil {
		return nil, err
	}
	return &DailyMeter{db: db, holder: holder, maxTokens: maxTokens, now: time.Now}, nil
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

// Reserve admits a request only if its bound fits today's remaining budget.
func (m *DailyMeter) Reserve(ctx context.Context, b Bound) (Ticket, error) {
	if b.InputTokens < 0 || b.OutputTokens <= 0 {
		return nil, ErrInvalid
	}
	tokens := b.InputTokens + b.OutputTokens
	day := m.day()
	if _, err := m.db.ExecContext(ctx, `INSERT OR IGNORE INTO llm_budget_daily (holder, day) VALUES (?, ?)`, m.holder, day); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrUndeterminable, err)
	}
	res, err := m.db.ExecContext(ctx, `UPDATE llm_budget_daily SET reserved_tokens = reserved_tokens + ?
		WHERE holder = ? AND day = ? AND blocked = 0 AND used_tokens + reserved_tokens + ? <= ?`,
		tokens, m.holder, day, tokens, m.maxTokens)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrUndeterminable, err)
	}
	if n, _ := res.RowsAffected(); n != 1 {
		if _, _, blocked, err := m.Used(ctx); err == nil && blocked {
			return nil, ErrUndeterminable
		}
		return nil, ErrExhausted
	}
	return &dailyTicket{m: m, day: day, tokens: tokens, bound: b}, nil
}

type dailyTicket struct {
	m      *DailyMeter
	day    string
	tokens int64
	bound  Bound
	once   sync.Once
}

func (t *dailyTicket) Settle(o Outcome, u Usage) error {
	err := fmt.Errorf("budget: ticket settled twice")
	t.once.Do(func() {
		charge, block := t.tokens, 0
		switch {
		case o == NotSent:
			charge = 0
		case o == Failed:
		case !u.Known || u.Validate() != nil:
			block = 1
		case u.InputTokens > t.bound.InputTokens || u.OutputTokens > t.bound.OutputTokens:
			charge, block = u.InputTokens+u.OutputTokens, 1
		default:
			charge = u.InputTokens + u.OutputTokens
		}
		_, err = t.m.db.Exec(`UPDATE llm_budget_daily SET reserved_tokens = reserved_tokens - ?, used_tokens = used_tokens + ?,
			blocked = MAX(blocked, ?) WHERE holder = ? AND day = ?`, t.tokens, charge, block, t.m.holder, t.day)
	})
	return err
}
