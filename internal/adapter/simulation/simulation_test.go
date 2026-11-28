// internal/adapter/simulation/simulation_test.go
package simulation

import (
	"context"
	"errors"
	"math"
	"testing"
	"time"

	"github.com/Lord1Egypt/atum/internal/adapter"
)

func TestSimAdapter_PlaceMarketOrder(t *testing.T) {
	sim := New("test-sim", 10000)
	ctx := context.Background()

	if err := sim.Connect(ctx); err != nil {
		t.Fatal(err)
	}

	sim.SetPrice("BTC/USDT", 67000)

	order, err := sim.PlaceOrder(ctx, adapter.Order{
		Symbol: "BTC/USDT",
		Side:   adapter.SideBuy,
		Type:   adapter.OrderTypeMarket,
		Size:   0.1,
	})
	if err != nil {
		t.Fatal(err)
	}
	if order.Status != adapter.OrderStatusFilled {
		t.Errorf("expected filled, got %s", order.Status)
	}
	if order.FilledAt != 67000 {
		t.Errorf("expected fill at 67000, got %f", order.FilledAt)
	}

	positions, _ := sim.GetPositions(ctx)
	if len(positions) != 1 {
		t.Fatalf("expected 1 position, got %d", len(positions))
	}
	if positions[0].Size != 0.1 {
		t.Errorf("expected size 0.1, got %f", positions[0].Size)
	}

	balances, _ := sim.GetBalances(ctx)
	for _, b := range balances {
		if b.Asset == "USDT" {
			expected := 10000 - (67000 * 0.1)
			if b.Free != expected {
				t.Errorf("expected balance %f, got %f", expected, b.Free)
			}
		}
	}
}

func TestSimAdapter_Capabilities(t *testing.T) {
	sim := New("test", 10000)
	caps := sim.Capabilities()
	if caps.Name != "test" {
		t.Errorf("expected name test, got %s", caps.Name)
	}
}

func cash(t *testing.T, sim *SimAdapter) float64 {
	t.Helper()
	bals, err := sim.GetBalances(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	for _, b := range bals {
		if b.Asset == QuoteAsset {
			return b.Total
		}
	}
	return 0
}

func near(a, b float64) bool { return math.Abs(a-b) < 1e-9 }

// Regression for G0-04 (ATUM-001): a sell without holdings must not credit cash.
func TestSimAdapter_SellWithoutHoldingsRejected(t *testing.T) {
	sim := New("s", 10000)
	sim.SetPrice("BTC/USDT", 100)
	_, err := sim.PlaceOrder(context.Background(), adapter.Order{Symbol: "BTC/USDT", Side: adapter.SideSell, Type: adapter.OrderTypeMarket, Size: 5})
	if !errors.Is(err, ErrInsufficientHold) {
		t.Fatalf("want ErrInsufficientHold, got %v", err)
	}
	if got := cash(t, sim); got != 10000 {
		t.Fatalf("cash changed to %v", got)
	}
	// Overselling an existing position is rejected too.
	if _, err := sim.PlaceOrder(context.Background(), adapter.Order{Symbol: "BTC/USDT", Side: adapter.SideBuy, Type: adapter.OrderTypeMarket, Size: 1}); err != nil {
		t.Fatal(err)
	}
	if _, err := sim.PlaceOrder(context.Background(), adapter.Order{Symbol: "BTC/USDT", Side: adapter.SideSell, Type: adapter.OrderTypeMarket, Size: 2}); !errors.Is(err, ErrInsufficientHold) {
		t.Fatalf("oversell: want ErrInsufficientHold, got %v", err)
	}
}

// Regression for G0-05 (ATUM-002): limit and stop orders must not fill at market.
func TestSimAdapter_NonMarketOrdersRejected(t *testing.T) {
	sim := New("s", 10000)
	sim.SetPrice("BTC/USDT", 100)
	for _, typ := range []adapter.OrderType{adapter.OrderTypeLimit, adapter.OrderTypeStop, ""} {
		_, err := sim.PlaceOrder(context.Background(), adapter.Order{Symbol: "BTC/USDT", Side: adapter.SideBuy, Type: typ, Size: 1, Price: 50})
		if !errors.Is(err, ErrUnsupportedOrder) {
			t.Errorf("%q: want ErrUnsupportedOrder, got %v", typ, err)
		}
	}
	if got := cash(t, sim); got != 10000 {
		t.Fatalf("cash changed to %v", got)
	}
	if _, err := sim.GetOrderBook(context.Background(), "BTC/USDT", 5); err == nil {
		t.Fatal("order book must not be fabricated")
	}
}

// Regression for G0-06 (ATUM-003): buys pay the ask, sells receive the bid, and fees are charged.
func TestSimAdapter_SpreadAndFees(t *testing.T) {
	sim := New("s", 10000)
	if err := sim.SetFeeRate(0.001); err != nil {
		t.Fatal(err)
	}
	at := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	if err := sim.SetQuote("EUR/USD", 1.0998, 1.1002, at); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()

	p, err := sim.GetPrice(ctx, "EUR/USD")
	if err != nil || !p.Timestamp.Equal(at) || p.Bid != 1.0998 || p.Ask != 1.1002 {
		t.Fatalf("quote not preserved: %+v %v", p, err)
	}

	buy, err := sim.PlaceOrder(ctx, adapter.Order{Symbol: "EUR/USD", Side: adapter.SideBuy, Type: adapter.OrderTypeMarket, Size: 1000})
	if err != nil {
		t.Fatal(err)
	}
	if buy.FilledAt != 1.1002 || !near(buy.Fee, 1.1002) {
		t.Fatalf("buy fill %v fee %v", buy.FilledAt, buy.Fee)
	}
	sell, err := sim.PlaceOrder(ctx, adapter.Order{Symbol: "EUR/USD", Side: adapter.SideSell, Type: adapter.OrderTypeMarket, Size: 1000})
	if err != nil {
		t.Fatal(err)
	}
	if sell.FilledAt != 1.0998 || !near(sell.Fee, 1.0998) {
		t.Fatalf("sell fill %v fee %v", sell.FilledAt, sell.Fee)
	}
	// Round trip at an unchanged quote loses exactly the spread plus both fees.
	want := 10000 - 1000*(1.1002-1.0998) - 1.1002 - 1.0998
	if got := cash(t, sim); !near(got, want) {
		t.Fatalf("cash %v, want %v", got, want)
	}
	if pos, _ := sim.GetPositions(ctx); len(pos) != 0 {
		t.Fatalf("position should be closed, got %+v", pos)
	}
}

func TestSimAdapter_BuyRequiresFundsIncludingFee(t *testing.T) {
	sim := New("s", 100)
	if err := sim.SetFeeRate(0.01); err != nil {
		t.Fatal(err)
	}
	sim.SetPrice("X", 100)
	_, err := sim.PlaceOrder(context.Background(), adapter.Order{Symbol: "X", Side: adapter.SideBuy, Type: adapter.OrderTypeMarket, Size: 1})
	if !errors.Is(err, ErrInsufficientFunds) {
		t.Fatalf("want ErrInsufficientFunds, got %v", err)
	}
	if got := cash(t, sim); got != 100 {
		t.Fatalf("cash changed to %v", got)
	}
}

func TestSimAdapter_InvalidInputs(t *testing.T) {
	sim := New("s", 100)
	if err := sim.SetQuote("X", 2, 1, time.Now()); err == nil {
		t.Error("crossed quote must be rejected")
	}
	if err := sim.SetQuote("X", 1, 2, time.Time{}); err == nil {
		t.Error("quote without time must be rejected")
	}
	if err := sim.SetFeeRate(math.NaN()); err == nil {
		t.Error("NaN fee must be rejected")
	}
	sim.SetPrice("X", 1)
	for _, size := range []float64{0, -1, math.NaN(), math.Inf(1)} {
		if _, err := sim.PlaceOrder(context.Background(), adapter.Order{Symbol: "X", Side: adapter.SideBuy, Type: adapter.OrderTypeMarket, Size: size}); err == nil {
			t.Errorf("size %v must be rejected", size)
		}
	}
	if _, err := sim.PlaceOrder(context.Background(), adapter.Order{Symbol: "NOQUOTE", Side: adapter.SideBuy, Type: adapter.OrderTypeMarket, Size: 1}); !errors.Is(err, ErrNoQuote) {
		t.Errorf("want ErrNoQuote, got %v", err)
	}
}

// Conservation: cash plus holdings at a flat zero-spread, zero-fee quote stays
// constant across any sequence of accepted orders.
func TestSimAdapter_ConservationAtFlatPrice(t *testing.T) {
	sim := New("s", 10000)
	sim.SetPrice("X", 10)
	ctx := context.Background()
	seq := []struct {
		side adapter.Side
		size float64
	}{{adapter.SideBuy, 3}, {adapter.SideBuy, 7.5}, {adapter.SideSell, 2}, {adapter.SideSell, 100}, {adapter.SideBuy, 2000}, {adapter.SideSell, 8.5}}
	for _, o := range seq {
		sim.PlaceOrder(ctx, adapter.Order{Symbol: "X", Side: o.side, Type: adapter.OrderTypeMarket, Size: o.size})
		pos, _ := sim.GetPositions(ctx)
		total := cash(t, sim)
		for _, p := range pos {
			total += p.Size * p.CurrentPrice
		}
		if !near(total, 10000) {
			t.Fatalf("after %v %v: equity %v", o.side, o.size, total)
		}
	}
}
