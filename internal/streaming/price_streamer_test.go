package streaming

import (
	"context"
	"testing"
	"time"

	"github.com/Lord1Egypt/atum/internal/adapter"
	"github.com/Lord1Egypt/atum/internal/engine"
)

type mockAdapter struct {
	name      string
	connected bool
	prices    map[string]*adapter.Price
}

func (m *mockAdapter) Name() string                  { return m.name }
func (m *mockAdapter) IsConnected() bool             { return m.connected }
func (m *mockAdapter) Capabilities() adapter.AdapterCaps { return adapter.AdapterCaps{} }
func (m *mockAdapter) GetPrice(ctx context.Context, symbol string) (*adapter.Price, error) {
	if p, ok := m.prices[symbol]; ok {
		return p, nil
	}
	return &adapter.Price{Symbol: symbol, Last: 64000}, nil
}
func (m *mockAdapter) GetCandles(ctx context.Context, symbol, timeframe string, limit int) ([]adapter.Candle, error) {
	return nil, nil
}
func (m *mockAdapter) GetOrderBook(ctx context.Context, symbol string, depth int) (*adapter.OrderBook, error) {
	return nil, nil
}
func (m *mockAdapter) PlaceOrder(ctx context.Context, order adapter.Order) (*adapter.Order, error) {
	return nil, nil
}
func (m *mockAdapter) CancelOrder(ctx context.Context, orderID string) error { return nil }
func (m *mockAdapter) GetOpenOrders(ctx context.Context) ([]adapter.Order, error) {
	return nil, nil
}
func (m *mockAdapter) GetBalances(ctx context.Context) ([]adapter.Balance, error) {
	return nil, nil
}
func (m *mockAdapter) GetPositions(ctx context.Context) ([]adapter.Position, error) {
	return nil, nil
}
func (m *mockAdapter) Connect(ctx context.Context) error { return nil }
func (m *mockAdapter) Disconnect() error                 { return nil }

func TestPriceStreamer_PublishesPriceUpdate(t *testing.T) {
	bus := engine.NewEventBus()
	adp := &mockAdapter{name: "test", connected: true}

	ps := NewPriceStreamer(PriceStreamerConfig{
		Adapters:     map[string]adapter.TradingAdapter{"test": adp},
		Bus:          bus,
		Symbols:      []string{"BTC/USDT"},
		PollInterval: 100 * time.Millisecond,
	})

	received := make(chan engine.Event, 1)
	bus.Subscribe("price.update", func(e engine.Event) {
		received <- e
	})

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go ps.Start(ctx)

	select {
	case ev := <-received:
		if ev.Data["symbol"] != "BTC/USDT" {
			t.Errorf("expected symbol BTC/USDT, got %v", ev.Data["symbol"])
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timeout waiting for price update")
	}
}

func TestPriceStreamer_CalculatesChangePct(t *testing.T) {
	ps := &PriceStreamer{prevPrices: make(map[string]float64)}
	ps.prevPrices["BTC/USDT"] = 60000

	pct := ps.calcChangePct("BTC/USDT", 63000)
	if pct != 5.0 {
		t.Errorf("expected 5.0%%, got %f%%", pct)
	}
}

// Price history is keyed by venue and symbol, and events carry provenance
// (A13): a second venue's first quote shows no change against the first
// venue's price.
func TestPriceStreamer_VenuesDoNotMix(t *testing.T) {
	bus := engine.NewEventBus()
	ps := NewPriceStreamer(PriceStreamerConfig{Bus: bus})
	ch := make(chan engine.Event, 2)
	bus.Subscribe("price.update", func(e engine.Event) { ch <- e })
	ps.publishPrice("venue-a", "BTC/USDT", &adapter.Price{Last: 100})
	ps.publishPrice("venue-b", "BTC/USDT", &adapter.Price{Last: 200, Provenance: adapter.ProvenanceSynthetic})
	for i := 0; i < 2; i++ {
		var e engine.Event
		select {
		case e = <-ch:
		case <-time.After(2 * time.Second):
			t.Fatal("timeout")
		}
		if e.Data["exchange"] == "venue-b" {
			if e.Data["change_pct"] != 0.0 || e.Data["provenance"] != adapter.ProvenanceSynthetic {
				t.Fatalf("venue-b event %+v", e.Data)
			}
		} else if e.Data["provenance"] != adapter.ProvenanceObserved || e.Data["source"] != "venue-a" {
			t.Fatalf("venue-a event %+v", e.Data)
		}
	}
}
