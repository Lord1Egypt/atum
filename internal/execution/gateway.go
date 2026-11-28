// Package execution is the single boundary every order mutation passes through.
//
// ATUM is a fictional-account research environment: only venues that
// implement VirtualVenue may receive orders. External exchange adapters remain
// usable for read-only market data, but the gateway refuses to route orders to
// them regardless of configuration.
package execution

import (
	"context"
	"errors"
	"fmt"
	"math"
	"strings"
	"sync"
	"time"

	"github.com/Lord1Egypt/atum/internal/adapter"
	"github.com/Lord1Egypt/atum/internal/risk"
)

// VirtualVenue marks an ATUM-owned fictional venue. Only such venues accept
// orders through the gateway.
type VirtualVenue interface {
	adapter.TradingAdapter
	VirtualOnly()
}

var (
	ErrExternalExecution = errors.New("execution denied: only ATUM virtual venues accept orders in research mode")
	ErrNoRiskEngine      = errors.New("execution denied: risk engine not configured")
	ErrInvalidOrder      = errors.New("execution denied: invalid order")
	ErrStaleQuote        = errors.New("execution denied: stale or missing quote")
	ErrRiskRejected      = errors.New("execution denied: risk limits")
	ErrInsufficientHold  = errors.New("execution denied: insufficient holdings to sell")
	// ErrUnenforcedStop means a stop-loss was supplied but the venue has no
	// resting protective orders, so it would not protect the position.
	ErrUnenforcedStop = errors.New("execution denied: stop_loss is not enforced by ATUM virtual venues (no resting protective orders); omit it, position and exposure limits apply")
	// ErrAccounting means the venue cannot report the inputs of the
	// daily-loss limit, so new exposure is refused.
	ErrAccounting = errors.New("execution denied: daily PnL unavailable")
)

// QuoteFiller is a virtual venue that fills at the quote snapshot the gateway
// authorized, so risk checks and fills use the same price.
type QuoteFiller interface {
	FillAtQuote(ctx context.Context, order adapter.Order, q adapter.Price) (*adapter.Order, error)
}

// PnLReporter reports realized PnL net of fees for one UTC trading day.
type PnLReporter interface {
	RealizedPnLOnDay(ctx context.Context, day time.Time) (float64, error)
}

// MaxSpreadPct bounds (ask-bid)/bid for an accepted quote.
const MaxSpreadPct = 0.05

// maxClockSkew bounds how far in the future a quote timestamp may be.
const maxClockSkew = 2 * time.Second

// QuoteAssets are the balances counted as account cash for risk purposes.
var QuoteAssets = map[string]bool{"USDT": true, "USDC": true, "BUSD": true, "USD": true}

// DefaultMaxQuoteAge bounds how old a quote may be when an order is accepted.
const DefaultMaxQuoteAge = 30 * time.Second

// Gateway validates and authorizes orders before they reach a virtual venue.
type Gateway struct {
	mu          sync.Mutex
	risk        *risk.Engine
	maxQuoteAge time.Duration
	now         func() time.Time
}

// NewGateway returns a gateway enforcing the given risk engine.
func NewGateway(riskEngine *risk.Engine) *Gateway {
	return &Gateway{risk: riskEngine, maxQuoteAge: DefaultMaxQuoteAge, now: time.Now}
}

// Decision is the outcome of an authorized or rejected order.
type Decision struct {
	Order *adapter.Order    `json:"order,omitempty"`
	Risk  *risk.CheckResult `json:"risk,omitempty"`
}

// IsVirtual reports whether the venue is an ATUM-owned fictional venue.
func IsVirtual(venue adapter.TradingAdapter) bool {
	_, ok := venue.(VirtualVenue)
	return ok
}

// OrderLookup finds an order already recorded under a client order ID.
type OrderLookup interface {
	OrderByClientID(ctx context.Context, clientID string) (*adapter.Order, bool, error)
}

// ErrIdempotencyConflict means a client order ID was reused for a different
// order.
var ErrIdempotencyConflict = errors.New("execution denied: client order id reused for a different order")

// FeeRater reports the venue's proportional fee on notional, so buys are
// checked against cash including the fee.
type FeeRater interface {
	FeeRate() float64
}

// Evaluation is one authoritative risk decision for an order against one
// quote snapshot and the venue's state at that moment.
type Evaluation struct {
	Quote adapter.Price
	Risk  risk.CheckResult
}

// evaluate is the single risk evaluation used by both Preview and Place.
// The caller holds g.mu.
func (g *Gateway) evaluate(ctx context.Context, venue adapter.TradingAdapter, order adapter.Order, stopLoss float64) (Evaluation, error) {
	if venue == nil || !IsVirtual(venue) {
		return Evaluation{}, ErrExternalExecution
	}
	if err := ctx.Err(); err != nil {
		// A stopped experiment or cancelled request must not place a late order.
		return Evaluation{}, fmt.Errorf("execution denied: %w", err)
	}
	if g == nil || g.risk == nil {
		return Evaluation{}, ErrNoRiskEngine
	}
	if err := validate(order, stopLoss); err != nil {
		return Evaluation{}, err
	}
	if _, ok := venue.(QuoteFiller); !ok {
		return Evaluation{}, fmt.Errorf("%w: venue cannot fill at an authorized quote", ErrExternalExecution)
	}
	quote, err := venue.GetPrice(ctx, order.Symbol)
	if err != nil || quote == nil {
		return Evaluation{}, fmt.Errorf("%w: %v", ErrStaleQuote, err)
	}
	if err := g.validQuote(*quote, order.Symbol); err != nil {
		return Evaluation{}, err
	}
	positions, err := venue.GetPositions(ctx)
	if err != nil {
		return Evaluation{}, fmt.Errorf("execution denied: positions unavailable: %w", err)
	}
	var held float64
	for _, p := range positions {
		if p.Symbol == order.Symbol && p.Side == adapter.SideBuy {
			held += p.Size
		}
	}
	ev := Evaluation{Quote: *quote}
	if order.Side == adapter.SideSell {
		// Short selling is not modeled: a sell may only reduce an existing long.
		if held < order.Size {
			return Evaluation{}, fmt.Errorf("%w: hold %g %s, sell %g", ErrInsufficientHold, held, order.Symbol, order.Size)
		}
		ev.Risk = risk.CheckResult{Allowed: true, Reasons: []string{"reduces existing position"}}
		return ev, nil
	}
	state, err := PortfolioState(ctx, venue)
	if err != nil {
		return Evaluation{}, err
	}
	if state.DailyPnL, err = g.dailyPnL(ctx, venue, positions); err != nil {
		return Evaluation{}, err
	}
	state.SymbolExposure = held * quote.Bid
	ev.Risk = g.risk.Check(risk.TradeProposal{
		Symbol: order.Symbol, Side: "buy", Size: order.Size, Price: quote.Ask, StopLoss: stopLoss,
	}, state)
	fee := 0.0
	if fr, ok := venue.(FeeRater); ok {
		fee = fr.FeeRate()
	}
	if cost := order.Size * quote.Ask * (1 + fee); cost > state.Balance {
		ev.Risk.Allowed = false
		ev.Risk.Reasons = append(ev.Risk.Reasons, fmt.Sprintf("cost %.8f including fees exceeds available cash %.8f", cost, state.Balance))
	}
	if !ev.Risk.Allowed {
		return ev, fmt.Errorf("%w: %s", ErrRiskRejected, strings.Join(ev.Risk.Reasons, "; "))
	}
	return ev, nil
}

// Preview runs the same evaluation as Place without submitting anything.
// Its result is preliminary: Place re-evaluates against the then-current
// quote and state, and may reject an order that a preview allowed.
func (g *Gateway) Preview(ctx context.Context, venue adapter.TradingAdapter, order adapter.Order, stopLoss float64) (Evaluation, error) {
	if g == nil {
		return Evaluation{}, ErrNoRiskEngine
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.evaluate(ctx, venue, order, stopLoss)
}

// Place validates, risk-checks and submits an order. Evaluation and
// submission are serialized so concurrent orders cannot both pass against
// the same state, and the fill uses the evaluated quote.
func (g *Gateway) Place(ctx context.Context, venue adapter.TradingAdapter, order adapter.Order, stopLoss float64) (Decision, error) {
	if g == nil {
		return Decision{}, ErrNoRiskEngine
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	// A retry of an order that already filled returns the original fill; it
	// is not re-evaluated against a position that already includes it.
	if err := validate(order, stopLoss); err != nil {
		return Decision{}, err
	}
	if lk, ok := venue.(OrderLookup); ok && order.ClientOrderID != "" && IsVirtual(venue) {
		prev, found, err := lk.OrderByClientID(ctx, order.ClientOrderID)
		if err != nil {
			return Decision{}, fmt.Errorf("execution denied: order lookup failed: %w", err)
		}
		if found {
			if prev.Symbol != order.Symbol || prev.Side != order.Side || math.Abs(prev.Size-order.Size) > 1e-9 {
				return Decision{}, fmt.Errorf("%w: %q", ErrIdempotencyConflict, order.ClientOrderID)
			}
			replay := risk.CheckResult{Allowed: true, Reasons: []string{"idempotent replay of an earlier fill"}}
			return Decision{Order: prev, Risk: &replay}, nil
		}
	}
	ev, err := g.evaluate(ctx, venue, order, stopLoss)
	if err != nil {
		if ev.Risk.Reasons != nil {
			return Decision{Risk: &ev.Risk}, err
		}
		return Decision{}, err
	}
	filled, err := venue.(QuoteFiller).FillAtQuote(ctx, order, ev.Quote)
	if err != nil {
		return Decision{Risk: &ev.Risk}, err
	}
	return Decision{Order: filled, Risk: &ev.Risk}, nil
}

// Cancel cancels an order on a virtual venue only.
func (g *Gateway) Cancel(ctx context.Context, venue adapter.TradingAdapter, orderID string) error {
	if venue == nil || !IsVirtual(venue) {
		return ErrExternalExecution
	}
	if orderID == "" {
		return fmt.Errorf("%w: order_id is required", ErrInvalidOrder)
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	return venue.CancelOrder(ctx, orderID)
}

// PortfolioState derives risk inputs from the venue's actual state. It never
// substitutes a default balance: missing data is an error.
func PortfolioState(ctx context.Context, venue adapter.TradingAdapter) (risk.PortfolioState, error) {
	balances, err := venue.GetBalances(ctx)
	if err != nil {
		return risk.PortfolioState{}, fmt.Errorf("execution denied: balances unavailable: %w", err)
	}
	positions, err := venue.GetPositions(ctx)
	if err != nil {
		return risk.PortfolioState{}, fmt.Errorf("execution denied: positions unavailable: %w", err)
	}
	var state risk.PortfolioState
	for _, b := range balances {
		if QuoteAssets[strings.ToUpper(b.Asset)] {
			state.Balance += b.Total
		}
	}
	state.OpenPositions = len(positions)
	for _, p := range positions {
		state.TotalExposure += p.Size * p.CurrentPrice
	}
	return state, nil
}

func validate(o adapter.Order, stopLoss float64) error {
	if strings.TrimSpace(o.Symbol) == "" {
		return fmt.Errorf("%w: symbol is required", ErrInvalidOrder)
	}
	if o.Side != adapter.SideBuy && o.Side != adapter.SideSell {
		return fmt.Errorf("%w: side must be BUY or SELL", ErrInvalidOrder)
	}
	if o.Type != adapter.OrderTypeMarket {
		return fmt.Errorf("%w: only MARKET orders are supported by the virtual venue", ErrInvalidOrder)
	}
	if !positive(o.Size) {
		return fmt.Errorf("%w: size must be a positive finite number", ErrInvalidOrder)
	}
	if math.IsNaN(stopLoss) || math.IsInf(stopLoss, 0) || stopLoss < 0 {
		return fmt.Errorf("%w: stop_loss must be a non-negative finite number", ErrInvalidOrder)
	}
	if stopLoss > 0 {
		return ErrUnenforcedStop
	}
	return nil
}

// validQuote rejects quotes for another symbol, non-positive or crossed
// prices, an excessive spread, and stale or future timestamps.
func (g *Gateway) validQuote(q adapter.Price, symbol string) error {
	switch age := g.now().Sub(q.Timestamp); {
	case q.Symbol != "" && q.Symbol != symbol:
		return fmt.Errorf("%w: quote is for %s, not %s", ErrStaleQuote, q.Symbol, symbol)
	case !positive(q.Bid) || !positive(q.Ask) || q.Ask < q.Bid:
		return fmt.Errorf("%w: invalid bid/ask %v/%v", ErrStaleQuote, q.Bid, q.Ask)
	case (q.Ask-q.Bid)/q.Bid > MaxSpreadPct:
		return fmt.Errorf("%w: spread %.2f%% exceeds %.0f%%", ErrStaleQuote, (q.Ask-q.Bid)/q.Bid*100, MaxSpreadPct*100)
	case q.Timestamp.IsZero() || age > g.maxQuoteAge:
		return ErrStaleQuote
	case age < -maxClockSkew:
		return fmt.Errorf("%w: quote timestamp is in the future", ErrStaleQuote)
	}
	return nil
}

// dailyPnL is the UTC-day loss measure for the daily-loss limit: realized
// PnL net of fees for today's fills, plus the unrealized PnL of open
// positions when it is negative (gains are not counted, so earlier paper
// gains cannot offset today's losses). Every position is marked at a fresh,
// valid bid; a missing price refuses new exposure.
func (g *Gateway) dailyPnL(ctx context.Context, venue adapter.TradingAdapter, positions []adapter.Position) (float64, error) {
	rep, ok := venue.(PnLReporter)
	if !ok {
		return 0, fmt.Errorf("%w: venue does not report realized PnL", ErrAccounting)
	}
	realized, err := rep.RealizedPnLOnDay(ctx, g.now())
	if err != nil || !finite(realized) {
		return 0, fmt.Errorf("%w: %v", ErrAccounting, err)
	}
	var unrealized float64
	for _, p := range positions {
		q, err := venue.GetPrice(ctx, p.Symbol)
		if err != nil || q == nil {
			return 0, fmt.Errorf("%w: no price for open position %s", ErrAccounting, p.Symbol)
		}
		if err := g.validQuote(*q, p.Symbol); err != nil {
			return 0, fmt.Errorf("%w: open position %s: %v", ErrAccounting, p.Symbol, err)
		}
		unrealized += (q.Bid - p.EntryPrice) * p.Size
	}
	if unrealized > 0 {
		unrealized = 0
	}
	return realized + unrealized, nil
}

func finite(v float64) bool { return !math.IsNaN(v) && !math.IsInf(v, 0) }

func positive(v float64) bool {
	return v > 0 && !math.IsInf(v, 0) && !math.IsNaN(v)
}
