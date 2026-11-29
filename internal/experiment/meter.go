package experiment

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/Lord1Egypt/atum/internal/budget"
)

// errFenced means a reservation came from a superseded run generation.
var errFenced = errors.New("budget: run was stopped or superseded; request not sent")

// meter implements budget.Meter for one experiment run. Reservations and
// settlements are single guarded SQL statements (with the usage event in
// the same transaction), so concurrent requests cannot overshoot the cap and
// a crash leaves outstanding reservations that recovery charges in full.
type meter struct {
	m      *Manager
	id     string
	gen    int64
	spec   Spec
	prices budget.Prices
	priced bool

	mu  sync.Mutex
	err error // first persistence error; the run stops
}

func (mt *meter) persistErr() error {
	mt.mu.Lock()
	defer mt.mu.Unlock()
	return mt.err
}

func (mt *meter) fail(err error) error {
	mt.mu.Lock()
	if mt.err == nil {
		mt.err = err
	}
	mt.mu.Unlock()
	return fmt.Errorf("%w: %v", ErrPersistence, err)
}

// Reserve admits a request only if its upper bound fits the remaining
// budget. Reservations are fenced by generation and blocked while spending
// is undeterminable.
func (mt *meter) Reserve(ctx context.Context, b budget.Bound) (budget.Ticket, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := mt.persistErr(); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrPersistence, err)
	}
	if b.InputTokens < 0 || b.OutputTokens <= 0 {
		return nil, budget.ErrInvalid
	}
	tokens := b.InputTokens + b.OutputTokens
	var cost float64
	if mt.priced {
		cost = mt.prices.Cost(b.InputTokens, b.OutputTokens)
	} else if mt.spec.MaxCostUSD > 0 {
		return nil, fmt.Errorf("%w: prices unknown under a cost cap", budget.ErrUndeterminable)
	}
	res, err := mt.m.db.Exec(`UPDATE experiments SET tokens_reserved = tokens_reserved + ?, cost_reserved = cost_reserved + ?
		WHERE id = ? AND generation = ? AND status = ? AND usage_unknown = 0
		AND tokens_used + tokens_reserved + ? <= ?
		AND (? <= 0 OR cost_usd + cost_reserved + ? <= ?)`,
		tokens, cost, mt.id, mt.gen, Running, tokens, mt.spec.MaxTokens, mt.spec.MaxCostUSD, cost, mt.spec.MaxCostUSD)
	if err != nil {
		return nil, mt.fail(err)
	}
	if n, _ := res.RowsAffected(); n == 1 {
		return &ticket{mt: mt, tokens: tokens, cost: cost, bound: b}, nil
	}
	var gen int64
	var status Status
	var unknown int
	if err := mt.m.db.QueryRow(`SELECT generation, status, usage_unknown FROM experiments WHERE id = ?`, mt.id).Scan(&gen, &status, &unknown); err != nil {
		return nil, mt.fail(err)
	}
	switch {
	case gen != mt.gen || status != Running:
		return nil, errFenced
	case unknown != 0:
		return nil, budget.ErrUndeterminable
	default:
		return nil, budget.ErrExhausted
	}
}

type ticket struct {
	mt     *meter
	tokens int64
	cost   float64
	bound  budget.Bound
	once   sync.Once
}

// Settle converts the reservation into a charge:
//   - NotSent: nothing charged;
//   - Failed: the full reservation is charged (the provider may have billed);
//   - Completed with known usage: actual tokens and cost are charged; if the
//     actual exceeds the bound, spending is marked undeterminable;
//   - Completed without usage: the reservation is charged and spending is
//     marked undeterminable, which blocks further requests.
//
// Settlement is not fenced by generation: real spend is always recorded.
func (t *ticket) Settle(o budget.Outcome, u budget.Usage) error {
	var err error
	ran := false
	t.once.Do(func() { ran = true; err = t.settle(o, u) })
	if !ran {
		return fmt.Errorf("budget: ticket settled twice")
	}
	return err
}

func (t *ticket) settle(o budget.Outcome, u budget.Usage) error {
	mt := t.mt
	chargeTokens, chargeCost := t.tokens, t.cost
	unknown := 0
	text := ""
	switch {
	case o == budget.NotSent:
		chargeTokens, chargeCost = 0, 0
		text = "request not sent; reservation released"
	case o == budget.Failed:
		text = fmt.Sprintf("request failed or was cancelled; charged the full reservation (%d tokens)", t.tokens)
	case !u.Known:
		unknown = 1
		text = fmt.Sprintf("provider reported no usage; charged the full reservation (%d tokens) and blocked further requests", t.tokens)
	case u.Validate() != nil:
		unknown = 1
		text = "provider reported invalid usage; charged the full reservation and blocked further requests"
	default:
		chargeTokens = u.InputTokens + u.OutputTokens
		if mt.priced {
			chargeCost = mt.prices.Cost(u.InputTokens, u.OutputTokens)
		} else {
			chargeCost = 0
		}
		text = fmt.Sprintf("usage: %d input + %d output tokens", u.InputTokens, u.OutputTokens)
		if u.InputTokens > t.bound.InputTokens || u.OutputTokens > t.bound.OutputTokens {
			unknown = 1
			text += "; exceeded the reserved upper bound, further requests blocked"
		}
	}
	ts := mt.m.now().Format(time.RFC3339Nano)
	err := mt.m.inTx(func(tx *sql.Tx) error {
		// The reservation must still be held: a release that would make it
		// negative means double settlement or a recovery race, and fails.
		res, err := tx.Exec(`UPDATE experiments SET tokens_reserved = tokens_reserved - ?, cost_reserved = MAX(0, cost_reserved - ?),
			tokens_used = tokens_used + ?, cost_usd = cost_usd + ?, usage_unknown = MAX(usage_unknown, ?)
			WHERE id = ? AND tokens_reserved >= ?`,
			t.tokens, t.cost, chargeTokens, chargeCost, unknown, mt.id, t.tokens)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n != 1 {
			return fmt.Errorf("reservation of %d tokens is no longer held; refusing a negative balance", t.tokens)
		}
		return insertEvent(tx, mt.id, Event{Kind: "usage", Tokens: chargeTokens, Text: fmt.Sprintf("%s; cost $%.6f", text, chargeCost)}, ts)
	})
	if err != nil {
		return mt.fail(err)
	}
	return nil
}
