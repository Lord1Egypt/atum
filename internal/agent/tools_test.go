package agent

import (
	"context"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/Lord1Egypt/atum/internal/adapter"
	"github.com/Lord1Egypt/atum/internal/adapter/simulation"
	"github.com/Lord1Egypt/atum/internal/config"
	"github.com/Lord1Egypt/atum/internal/risk"
)

// liveExchange stands in for a real exchange adapter and counts order attempts.
type liveExchange struct {
	adapter.TradingAdapter
	placed atomic.Int32
}

func (l *liveExchange) Name() string { return "binance" }
func (l *liveExchange) PlaceOrder(context.Context, adapter.Order) (*adapter.Order, error) {
	l.placed.Add(1)
	return &adapter.Order{ID: "live-1", Status: adapter.OrderStatusFilled}, nil
}
func (l *liveExchange) GetBalances(context.Context) ([]adapter.Balance, error) {
	return []adapter.Balance{{Asset: "USDT", Total: 5000, Free: 5000}}, nil
}
func (l *liveExchange) GetPositions(context.Context) ([]adapter.Position, error) { return nil, nil }

// Regression for G0-01: the place_order tool must never reach an external exchange.
func TestPlaceOrderToolDeniesExternalExchange(t *testing.T) {
	live := &liveExchange{}
	tr := NewToolRegistry(map[string]adapter.TradingAdapter{"binance": live}, risk.NewEngine(risk.DefaultLimits()), nil, nil)

	res := tr.Execute(context.Background(), ToolCall{ID: "1", Name: "place_order", Input: map[string]any{
		"symbol": "BTC/USDT", "side": "BUY", "type": "MARKET", "size": 0.001, "exchange": "binance",
	}})
	if !res.IsError || !strings.Contains(res.Content, "only ATUM virtual venues") {
		t.Fatalf("expected denial, got %+v", res)
	}
	// Default exchange (no "exchange" field) must be denied too.
	res = tr.Execute(context.Background(), ToolCall{ID: "2", Name: "place_order", Input: map[string]any{
		"symbol": "BTC/USDT", "side": "BUY", "size": 0.001,
	}})
	if !res.IsError {
		t.Fatalf("expected denial for default exchange, got %+v", res)
	}
	if live.placed.Load() != 0 {
		t.Fatalf("external exchange received %d orders", live.placed.Load())
	}
}

func TestPlaceOrderToolVirtualVenue(t *testing.T) {
	sim := simulation.New("paper", 10000)
	sim.SetPrice("BTC/USDT", 100)
	tr := NewToolRegistry(map[string]adapter.TradingAdapter{"paper": sim}, risk.NewEngine(risk.DefaultLimits()), nil, nil)

	res := tr.Execute(context.Background(), ToolCall{ID: "1", Name: "place_order", Input: map[string]any{
		"symbol": "BTC/USDT", "side": "BUY", "size": 5.0, "exchange": "paper",
	}})
	if res.IsError || !strings.Contains(res.Content, `"status":"FILLED"`) {
		t.Fatalf("expected virtual fill, got %+v", res)
	}
}

// Regression for G0-02: risk_check must fail closed without a risk engine.
func TestRiskCheckFailsClosedWithoutEngine(t *testing.T) {
	sim := simulation.New("paper", 10000)
	tr := NewToolRegistry(map[string]adapter.TradingAdapter{"paper": sim}, nil, nil, nil)
	res := tr.Execute(context.Background(), ToolCall{ID: "1", Name: "risk_check", Input: map[string]any{
		"symbol": "BTC/USDT", "size": 1.0, "price": 100.0, "exchange": "paper",
	}})
	if !res.IsError || !strings.Contains(res.Content, `"allowed":false`) {
		t.Fatalf("expected fail-closed result, got %+v", res)
	}
}

// Regression for G0-03: risk and sizing use the real balance, never a $10,000 default.
func TestRiskToolsUseActualBalance(t *testing.T) {
	sim := simulation.New("paper", 0)
	tr := NewToolRegistry(map[string]adapter.TradingAdapter{"paper": sim}, risk.NewEngine(risk.DefaultLimits()), nil, nil)

	res := tr.Execute(context.Background(), ToolCall{ID: "1", Name: "risk_check", Input: map[string]any{
		"symbol": "BTC/USDT", "side": "buy", "size": 1.0, "price": 100.0, "exchange": "paper",
	}})
	if !strings.Contains(res.Content, `"allowed":false`) {
		t.Fatalf("empty account must not pass risk, got %+v", res)
	}

	res = tr.Execute(context.Background(), ToolCall{ID: "2", Name: "calculate_position_size", Input: map[string]any{
		"entry_price": 100.0, "stop_loss": 90.0, "exchange": "paper",
	}})
	if res.IsError || !strings.Contains(res.Content, `"balance":0`) || !strings.Contains(res.Content, `"recommended_size":0`) {
		t.Fatalf("expected zero balance and size, got %+v", res)
	}

	unknown := tr.Execute(context.Background(), ToolCall{ID: "3", Name: "risk_check", Input: map[string]any{
		"symbol": "BTC/USDT", "size": 1.0, "price": 100.0, "exchange": "nope",
	}})
	if !unknown.IsError {
		t.Fatalf("unknown venue must error, got %+v", unknown)
	}
}

func TestMockProviderUsesGateway(t *testing.T) {
	sim := simulation.New("paper", 10000)
	sim.SetPrice("BTC/USDT", 50000)
	cfg, _ := config.Load("")
	cfg.Agent.Model.Primary = "mock/fixture-agent"
	cfg.Agent.Watchlist = []string{"BTC/USDT"}
	live := &liveExchange{}
	a := New(cfg, map[string]adapter.TradingAdapter{"paper": sim, "binance": live}, risk.NewEngine(risk.DefaultLimits()), nil, nil, nil)

	resp, err := a.Run(context.Background(), []Message{{Role: "user", Content: "go"}})
	if err != nil {
		t.Fatal(err)
	}
	if len(resp.ToolsUsed) != 4 || resp.ToolsUsed[2].Name != "place_order" {
		t.Fatalf("unexpected tool sequence %+v", resp.ToolsUsed)
	}
	pos, _ := sim.GetPositions(context.Background())
	if len(pos) != 1 || pos[0].Size != 0.002 {
		t.Fatalf("expected a 0.002 BTC fictional position, got %+v\n%s", pos, resp.Content)
	}
	if live.placed.Load() != 0 {
		t.Fatal("mock run touched the external exchange")
	}
}
