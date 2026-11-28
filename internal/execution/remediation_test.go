package execution

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/Lord1Egypt/atum/internal/adapter"
	"github.com/Lord1Egypt/atum/internal/adapter/simulation"
	"github.com/Lord1Egypt/atum/internal/risk"
)

type quoteVenue struct {
	*simulation.SimAdapter
	q adapter.Price
}

func (v quoteVenue) GetPrice(context.Context, string) (*adapter.Price, error) {
	q := v.q
	return &q, nil
}

func TestInvalidQuotesRejected(t *testing.T) {
	now := time.Now()
	g := NewGateway(risk.NewEngine(risk.DefaultLimits()))
	for name, q := range map[string]adapter.Price{
		"future":       {Symbol: "BTC/USDT", Bid: 100, Ask: 100, Timestamp: now.Add(time.Minute)},
		"crossed":      {Symbol: "BTC/USDT", Bid: 101, Ask: 100, Timestamp: now},
		"wide spread":  {Symbol: "BTC/USDT", Bid: 100, Ask: 120, Timestamp: now},
		"other symbol": {Symbol: "ETH/USDT", Bid: 100, Ask: 100, Timestamp: now},
		"zero bid":     {Symbol: "BTC/USDT", Bid: 0, Ask: 100, Timestamp: now},
		"stale":        {Symbol: "BTC/USDT", Bid: 100, Ask: 100, Timestamp: now.Add(-time.Hour)},
	} {
		v := quoteVenue{SimAdapter: newSim(10000), q: q}
		if _, err := g.Place(context.Background(), v, market(adapter.SideBuy, 1), 0); !errors.Is(err, ErrStaleQuote) {
			t.Errorf("%s: want ErrStaleQuote, got %v", name, err)
		}
	}
}

// A stop-loss the venue cannot enforce is refused, never used to size risk (A07).
func TestUnenforcedStopLossRejected(t *testing.T) {
	sim := newSim(10000)
	g := NewGateway(risk.NewEngine(risk.DefaultLimits()))
	if _, err := g.Place(context.Background(), sim, market(adapter.SideBuy, 1), 95); !errors.Is(err, ErrUnenforcedStop) {
		t.Fatalf("want ErrUnenforcedStop, got %v", err)
	}
	if got := usdt(t, sim); got != 10000 {
		t.Fatalf("balance changed: %v", got)
	}
}

type lossVenue struct {
	*simulation.SimAdapter
	realized float64
}

func (v lossVenue) RealizedPnLOnDay(context.Context, time.Time) (float64, error) {
	return v.realized, nil
}

// The daily-loss limit is enforced from realized losses; risk-reducing sells
// remain allowed (A06).
func TestDailyLossLimitFromRealized(t *testing.T) {
	sim := newSim(10000)
	g := NewGateway(risk.NewEngine(risk.DefaultLimits()))
	if _, err := g.Place(context.Background(), sim, market(adapter.SideBuy, 5), 0); err != nil {
		t.Fatal(err)
	}
	v := lossVenue{SimAdapter: sim, realized: -600} // 6% of ~9500 > 5%
	if _, err := g.Place(context.Background(), v, market(adapter.SideBuy, 1), 0); !errors.Is(err, ErrRiskRejected) {
		t.Fatalf("buy after a 6%% daily loss: want ErrRiskRejected, got %v", err)
	}
	if _, err := g.Place(context.Background(), v, market(adapter.SideSell, 5), 0); err != nil {
		t.Fatalf("risk-reducing sell must stay allowed: %v", err)
	}
}

// Unrealized losses count toward the daily limit; unrealized gains do not.
func TestDailyLossLimitFromUnrealized(t *testing.T) {
	sim := newSim(10000)
	g := NewGateway(risk.NewEngine(risk.DefaultLimits()))
	if _, err := g.Place(context.Background(), sim, market(adapter.SideBuy, 5), 0); err != nil {
		t.Fatal(err)
	}
	sim.SetPrice("BTC/USDT", 1) // unrealized -495 on a 9500 balance: 5.2%
	if _, err := g.Place(context.Background(), sim, market(adapter.SideBuy, 1), 0); !errors.Is(err, ErrRiskRejected) {
		t.Fatalf("want ErrRiskRejected, got %v", err)
	}
	sim.SetPrice("BTC/USDT", 100)
	if _, err := g.Place(context.Background(), sim, market(adapter.SideBuy, 1), 0); err != nil {
		t.Fatalf("recovered price must allow buys: %v", err)
	}
}

type missingPriceVenue struct {
	*simulation.SimAdapter
	missing string
}

func (v missingPriceVenue) GetPrice(ctx context.Context, symbol string) (*adapter.Price, error) {
	if symbol == v.missing {
		return nil, fmt.Errorf("no data")
	}
	return v.SimAdapter.GetPrice(ctx, symbol)
}

// Accounting that cannot be determined refuses new exposure; it is not zero.
func TestDailyLossUnavailableFailsClosed(t *testing.T) {
	sim := newSim(10000)
	sim.SetPrice("ETH/USDT", 10)
	g := NewGateway(risk.NewEngine(risk.DefaultLimits()))
	if _, err := g.Place(context.Background(), sim, adapter.Order{Symbol: "ETH/USDT", Side: adapter.SideBuy, Type: adapter.OrderTypeMarket, Size: 1}, 0); err != nil {
		t.Fatal(err)
	}
	v := missingPriceVenue{SimAdapter: sim, missing: "ETH/USDT"}
	if _, err := g.Place(context.Background(), v, market(adapter.SideBuy, 1), 0); !errors.Is(err, ErrAccounting) {
		t.Fatalf("want ErrAccounting, got %v", err)
	}
}
