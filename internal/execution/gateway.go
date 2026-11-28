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
)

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

// Place validates, risk-checks and submits an order. Checks and submission are
// serialized so concurrent orders cannot both pass against the same state.
func (g *Gateway) Place(ctx context.Context, venue adapter.TradingAdapter, order adapter.Order, stopLoss float64) (Decision, error) {
	if venue == nil || !IsVirtual(venue) {
		return Decision{}, ErrExternalExecution
	}
	if err := ctx.Err(); err != nil {
		// A stopped experiment or cancelled request must not place a late order.
		return Decision{}, fmt.Errorf("execution denied: %w", err)
	}
	if g == nil || g.risk == nil {
		return Decision{}, ErrNoRiskEngine
	}
	if err := validate(order, stopLoss); err != nil {
		return Decision{}, err
	}

	g.mu.Lock()
	defer g.mu.Unlock()

	quote, err := venue.GetPrice(ctx, order.Symbol)
	if err != nil || quote == nil {
		return Decision{}, fmt.Errorf("%w: %v", ErrStaleQuote, err)
	}
	ref := quote.Ask
	if order.Side == adapter.SideSell {
		ref = quote.Bid
	}
	if !positive(ref) || quote.Timestamp.IsZero() || g.now().Sub(quote.Timestamp) > g.maxQuoteAge {
		return Decision{}, ErrStaleQuote
	}

	positions, err := venue.GetPositions(ctx)
	if err != nil {
		return Decision{}, fmt.Errorf("execution denied: positions unavailable: %w", err)
	}

	var check risk.CheckResult
	if order.Side == adapter.SideBuy {
		state, err := PortfolioState(ctx, venue)
		if err != nil {
			return Decision{}, err
		}
		check = g.risk.Check(risk.TradeProposal{
			Symbol: order.Symbol, Side: "buy", Size: order.Size, Price: ref, StopLoss: stopLoss,
		}, state)
		if !check.Allowed {
			return Decision{Risk: &check}, fmt.Errorf("%w: %s", ErrRiskRejected, strings.Join(check.Reasons, "; "))
		}
	} else {
		// Short selling is not modeled: a sell may only reduce an existing long.
		var held float64
		for _, p := range positions {
			if p.Symbol == order.Symbol && p.Side == adapter.SideBuy {
				held += p.Size
			}
		}
		if held < order.Size {
			return Decision{}, fmt.Errorf("%w: hold %g %s, sell %g", ErrInsufficientHold, held, order.Symbol, order.Size)
		}
		check = risk.CheckResult{Allowed: true, Reasons: []string{"reduces existing position"}}
	}

	filled, err := venue.PlaceOrder(ctx, order)
	if err != nil {
		return Decision{Risk: &check}, err
	}
	return Decision{Order: filled, Risk: &check}, nil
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
	return nil
}

func positive(v float64) bool {
	return v > 0 && !math.IsInf(v, 0) && !math.IsNaN(v)
}
