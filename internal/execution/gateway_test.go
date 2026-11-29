package execution

import (
	"context"
	"errors"
	"math"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Lord1Egypt/atum/internal/adapter"
	"github.com/Lord1Egypt/atum/internal/adapter/simulation"
	"github.com/Lord1Egypt/atum/internal/risk"
)

// externalVenue stands in for a real exchange adapter (Binance, Bybit, ...):
// it is a TradingAdapter but not a VirtualVenue, and counts order attempts.
type externalVenue struct {
	adapter.TradingAdapter
	placed   atomic.Int32
	canceled atomic.Int32
}

func (e *externalVenue) Name() string { return "binance" }
func (e *externalVenue) PlaceOrder(context.Context, adapter.Order) (*adapter.Order, error) {
	e.placed.Add(1)
	return &adapter.Order{Status: adapter.OrderStatusFilled}, nil
}
func (e *externalVenue) CancelOrder(context.Context, string) error {
	e.canceled.Add(1)
	return nil
}

// staleVenue is a virtual venue whose quote is old.
type staleVenue struct{ *simulation.SimAdapter }

func (s staleVenue) GetPrice(ctx context.Context, symbol string) (*adapter.Price, error) {
	p, err := s.SimAdapter.GetPrice(ctx, symbol)
	if err != nil {
		return nil, err
	}
	p.Timestamp = time.Now().Add(-time.Hour)
	return p, nil
}

func newSim(balance float64) *simulation.SimAdapter {
	sim := simulation.New("paper", balance)
	sim.SetPrice("BTC/USDT", 100)
	return sim
}

func market(side adapter.Side, size float64) adapter.Order {
	return adapter.Order{Symbol: "BTC/USDT", Side: side, Type: adapter.OrderTypeMarket, Size: size}
}

func usdt(t *testing.T, v adapter.TradingAdapter) float64 {
	t.Helper()
	bals, err := v.GetBalances(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	for _, b := range bals {
		if b.Asset == "USDT" {
			return b.Total
		}
	}
	return 0
}

func TestPlaceDeniesExternalVenue(t *testing.T) {
	ext := &externalVenue{}
	g := NewGateway(risk.NewEngine(risk.DefaultLimits()))

	_, err := g.Place(context.Background(), ext, market(adapter.SideBuy, 1), 0)
	if !errors.Is(err, ErrExternalExecution) {
		t.Fatalf("want ErrExternalExecution, got %v", err)
	}
	if err := g.Cancel(context.Background(), ext, "x"); !errors.Is(err, ErrExternalExecution) {
		t.Fatalf("cancel: want ErrExternalExecution, got %v", err)
	}
	if ext.placed.Load() != 0 || ext.canceled.Load() != 0 {
		t.Fatalf("external venue received %d orders and %d cancels", ext.placed.Load(), ext.canceled.Load())
	}
	if _, err := g.Place(context.Background(), nil, market(adapter.SideBuy, 1), 0); !errors.Is(err, ErrExternalExecution) {
		t.Fatalf("nil venue: want ErrExternalExecution, got %v", err)
	}
}

func TestPlaceFailsClosedWithoutRiskEngine(t *testing.T) {
	sim := newSim(10000)
	_, err := NewGateway(nil).Place(context.Background(), sim, market(adapter.SideBuy, 1), 0)
	if !errors.Is(err, ErrNoRiskEngine) {
		t.Fatalf("want ErrNoRiskEngine, got %v", err)
	}
	if got := usdt(t, sim); got != 10000 {
		t.Fatalf("balance changed to %v", got)
	}
}

func TestPlaceRejectsInvalidOrders(t *testing.T) {
	sim := newSim(10000)
	g := NewGateway(risk.NewEngine(risk.DefaultLimits()))
	cases := map[string]adapter.Order{
		"nan size":      market(adapter.SideBuy, math.NaN()),
		"inf size":      market(adapter.SideBuy, math.Inf(1)),
		"negative size": market(adapter.SideBuy, -1),
		"zero size":     market(adapter.SideBuy, 0),
		"bad side":      {Symbol: "BTC/USDT", Side: "HOLD", Type: adapter.OrderTypeMarket, Size: 1},
		"limit order":   {Symbol: "BTC/USDT", Side: adapter.SideBuy, Type: adapter.OrderTypeLimit, Size: 1, Price: 50},
		"no symbol":     {Side: adapter.SideBuy, Type: adapter.OrderTypeMarket, Size: 1},
	}
	for name, o := range cases {
		if _, err := g.Place(context.Background(), sim, o, 0); !errors.Is(err, ErrInvalidOrder) {
			t.Errorf("%s: want ErrInvalidOrder, got %v", name, err)
		}
	}
	if _, err := g.Place(context.Background(), sim, market(adapter.SideBuy, 1), math.NaN()); !errors.Is(err, ErrInvalidOrder) {
		t.Errorf("nan stop loss: want ErrInvalidOrder, got %v", err)
	}
	if got := usdt(t, sim); got != 10000 {
		t.Fatalf("balance changed to %v", got)
	}
}

// Regression for G0-03: an empty account must not be treated as $10,000.
func TestPlaceUsesActualBalanceNotFallback(t *testing.T) {
	sim := newSim(0)
	_, err := NewGateway(risk.NewEngine(risk.DefaultLimits())).Place(context.Background(), sim, market(adapter.SideBuy, 1), 0)
	if !errors.Is(err, ErrRiskRejected) {
		t.Fatalf("want ErrRiskRejected for empty account, got %v", err)
	}
}

// Regression for G0-04 (ATUM-001): selling without holdings must not mint cash.
func TestPlaceRejectsSellWithoutHoldings(t *testing.T) {
	sim := newSim(10000)
	_, err := NewGateway(risk.NewEngine(risk.DefaultLimits())).Place(context.Background(), sim, market(adapter.SideSell, 5), 0)
	if !errors.Is(err, ErrInsufficientHold) {
		t.Fatalf("want ErrInsufficientHold, got %v", err)
	}
	if got := usdt(t, sim); got != 10000 {
		t.Fatalf("sell without holdings changed balance to %v", got)
	}
}

func TestPlaceRejectsStaleQuote(t *testing.T) {
	v := staleVenue{newSim(10000)}
	_, err := NewGateway(risk.NewEngine(risk.DefaultLimits())).Place(context.Background(), v, market(adapter.SideBuy, 1), 0)
	if !errors.Is(err, ErrStaleQuote) {
		t.Fatalf("want ErrStaleQuote, got %v", err)
	}
}

func TestPlaceRiskLimitEnforced(t *testing.T) {
	sim := newSim(10000)
	// 20 * 100 = 2000 = 20% of balance, above the 10% position limit.
	_, err := NewGateway(risk.NewEngine(risk.DefaultLimits())).Place(context.Background(), sim, market(adapter.SideBuy, 20), 0)
	if !errors.Is(err, ErrRiskRejected) {
		t.Fatalf("want ErrRiskRejected, got %v", err)
	}
}

func TestPlaceBuyThenSell(t *testing.T) {
	sim := newSim(10000)
	g := NewGateway(risk.NewEngine(risk.DefaultLimits()))
	d, err := g.Place(context.Background(), sim, market(adapter.SideBuy, 5), 0)
	if err != nil {
		t.Fatalf("buy: %v", err)
	}
	if d.Order == nil || d.Order.Status != adapter.OrderStatusFilled || d.Risk == nil || !d.Risk.Allowed {
		t.Fatalf("unexpected decision %+v", d)
	}
	if _, err := g.Place(context.Background(), sim, market(adapter.SideSell, 6), 0); !errors.Is(err, ErrInsufficientHold) {
		t.Fatalf("oversell: want ErrInsufficientHold, got %v", err)
	}
	if _, err := g.Place(context.Background(), sim, market(adapter.SideSell, 5), 0); err != nil {
		t.Fatalf("sell: %v", err)
	}
	if got := usdt(t, sim); got != 10000 {
		t.Fatalf("round trip at a flat price should restore 10000, got %v", got)
	}
}

// Concurrent orders are serialized: the number accepted equals the number a
// sequential run accepts, so limits cannot be raced past.
func TestPlaceConcurrentMatchesSequential(t *testing.T) {
	limits := risk.DefaultLimits()
	limits.MaxOpenPositions = 100

	seq := newSim(10000)
	gs := NewGateway(risk.NewEngine(limits))
	want := 0
	for i := 0; i < 50; i++ {
		if _, err := gs.Place(context.Background(), seq, market(adapter.SideBuy, 5), 0); err == nil {
			want++
		}
	}

	par := newSim(10000)
	gp := NewGateway(risk.NewEngine(limits))
	var got atomic.Int32
	var wg sync.WaitGroup
	for i := 0; i < 50; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := gp.Place(context.Background(), par, market(adapter.SideBuy, 5), 0); err == nil {
				got.Add(1)
			}
		}()
	}
	wg.Wait()
	if want == 0 || want == 50 {
		t.Fatalf("test setup should accept some but not all orders, accepted %d", want)
	}
	if int(got.Load()) != want {
		t.Fatalf("concurrent accepted %d, sequential accepted %d", got.Load(), want)
	}
}
