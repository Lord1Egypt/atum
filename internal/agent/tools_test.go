package agent

import (
	"context"
	"strings"
	"sync/atomic"
	"testing"
	"time"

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

// Regression for G0-14: sub-agent insights reach the agent's prompt, in a
// stable order, labeled, and stale ones are dropped.
func TestSubAgentInsightsInPrompt(t *testing.T) {
	cfg, _ := config.Load("")
	a := New(cfg, nil, nil, nil, nil, nil)
	clock := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	a.context.now = func() time.Time { return clock }
	a.SetSubAgentInsight("reflection", "old view")
	clock = clock.Add(40 * time.Minute)
	a.SetSubAgentInsight("narrative", "risk-off tone")
	a.SetSubAgentInsight("analysis", strings.Repeat("x", 5000))
	clock = clock.Add(2 * time.Minute)

	p := a.context.BuildSystemPrompt(context.Background())
	if strings.Contains(p, "old view") {
		t.Fatal("stale insight must be dropped")
	}
	ai, ni := strings.Index(p, "### analysis"), strings.Index(p, "### narrative")
	if ai < 0 || ni < 0 || ai > ni {
		t.Fatalf("insights missing or unordered:\n%s", p)
	}
	if !strings.Contains(p, "hypotheses to verify") || !strings.Contains(p, "(2m0s ago)") {
		t.Fatalf("label or age missing:\n%s", p)
	}
	if strings.Count(p, "x") > 1600 {
		t.Fatal("insight not truncated")
	}
}

// RD2-008: the prompt summarizes every connected venue, fictional first.
func TestPortfolioSnapshotCoversAllVenues(t *testing.T) {
	cfg, _ := config.Load("")
	paper := simulation.New("paper", 1234)
	paper.Connect(context.Background())
	other := simulation.New("zeta", 99)
	other.Connect(context.Background())
	live := &connectedLive{liveExchange: &liveExchange{}}
	cb := NewContextBuilder(cfg, map[string]adapter.TradingAdapter{"binance": live, "paper": paper, "zeta": other}, nil, nil)
	for i := 0; i < 5; i++ {
		p := cb.BuildSystemPrompt(context.Background())
		pi, zi, bi := strings.Index(p, "Paper (fictional account) Balances"), strings.Index(p, "Zeta (fictional account) Balances"), strings.Index(p, "Binance (read-only external) Balances")
		if pi < 0 || zi < 0 || bi < 0 || !(pi < zi && zi < bi) {
			t.Fatalf("venues missing or unordered (%d %d %d):\n%s", pi, zi, bi, p)
		}
	}
}

type connectedLive struct{ *liveExchange }

func (c *connectedLive) IsConnected() bool { return true }
func (c *connectedLive) Capabilities() adapter.AdapterCaps {
	return adapter.AdapterCaps{Name: "binance"}
}

// Model-controlled tool parameters are bounded like the HTTP API.
func TestBacktestToolBounds(t *testing.T) {
	tr := NewToolRegistry(nil, nil, nil, nil)
	for _, in := range []map[string]any{
		{"symbol": "X", "days": 100000000.0}, {"symbol": "X", "days": -1.0}, {"symbol": "X", "capital": -5.0},
	} {
		if r := tr.Execute(context.Background(), ToolCall{ID: "1", Name: "backtest", Input: in}); !r.IsError || !strings.Contains(r.Content, "must be") {
			t.Errorf("%v: %+v", in, r)
		}
	}
}
