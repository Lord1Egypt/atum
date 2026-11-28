package agent

import (
	"context"
	"strings"
	"testing"

	"github.com/Lord1Egypt/atum/internal/adapter"
	"github.com/Lord1Egypt/atum/internal/adapter/simulation"
	"github.com/Lord1Egypt/atum/internal/config"
	"github.com/Lord1Egypt/atum/internal/risk"
)

func twoAccounts(t *testing.T) (*Agent, *simulation.SimAdapter, *simulation.SimAdapter) {
	t.Helper()
	a, b := simulation.New("acct-a", 10000), simulation.New("acct-b", 10000)
	for _, s := range []*simulation.SimAdapter{a, b} {
		s.SetPrice("BTC/USDT", 50000)
		s.SetPrice("ETH/USDT", 3000)
	}
	cfg, _ := config.Load("")
	cfg.Agent.Model.Primary = "mock/fixture-agent"
	cfg.Agent.Watchlist = []string{"ETH/USDT"}
	ag := New(cfg, map[string]adapter.TradingAdapter{"acct-a": a, "acct-b": b}, risk.NewEngine(risk.DefaultLimits()), nil, nil, nil)
	return ag, a, b
}

// Experiment A (scoped to acct-a, BTC/USDT) cannot read or mutate acct-b,
// trade an unauthorized symbol or change global alerts; an unscoped order on
// acct-a is pinned to acct-a.
func TestScopeBlocksCrossAccountAccess(t *testing.T) {
	ag, a, b := twoAccounts(t)
	ctx := WithScope(context.Background(), Scope{ExperimentID: "A", Venue: "acct-a", Symbols: []string{"BTC/USDT"}})
	denied := []ToolCall{
		{Name: "place_order", Input: map[string]any{"exchange": "acct-b", "symbol": "BTC/USDT", "side": "buy", "size": 0.001}},
		{Name: "cancel_order", Input: map[string]any{"exchange": "acct-b", "order_id": "x"}},
		{Name: "get_balances", Input: map[string]any{"exchange": "acct-b"}},
		{Name: "get_positions", Input: map[string]any{"exchange": "acct-b"}},
		{Name: "get_price", Input: map[string]any{"exchange": "acct-b", "symbol": "BTC/USDT"}},
		{Name: "place_order", Input: map[string]any{"exchange": "acct-a", "symbol": "ETH/USDT", "side": "buy", "size": 0.01}},
		{Name: "place_order", Input: map[string]any{"side": "buy", "size": 0.01}},
		{Name: "create_alert", Input: map[string]any{"symbol": "BTC/USDT", "condition": "above", "price": 1}},
	}
	for _, c := range denied {
		res := ag.tools.Execute(ctx, c)
		if !res.IsError || !strings.Contains(res.Content, "scope") {
			t.Errorf("%s %v must be denied by scope: %+v", c.Name, c.Input, res)
		}
	}
	res := ag.tools.Execute(ctx, ToolCall{Name: "place_order", Input: map[string]any{"symbol": "BTC/USDT", "side": "buy", "size": 0.001}})
	if res.IsError {
		t.Fatalf("authorized order rejected: %s", res.Content)
	}
	pa, _ := a.GetPositions(context.Background())
	pb, _ := b.GetPositions(context.Background())
	if len(pa) != 1 || len(pb) != 0 {
		t.Fatalf("order must land on acct-a only: a=%+v b=%+v", pa, pb)
	}
}

// The mock provider runs under the same scope: a scoped mock cycle trades
// only the scope's venue and symbol, never the global watchlist symbol or
// the first venue.
func TestMockProviderObeysScope(t *testing.T) {
	ag, a, b := twoAccounts(t)
	ctx := WithScope(context.Background(), Scope{ExperimentID: "B", Venue: "acct-b", Symbols: []string{"BTC/USDT"}})
	if _, err := ag.Run(ctx, []Message{{Role: "user", Content: "cycle"}}); err != nil {
		t.Fatal(err)
	}
	pa, _ := a.GetPositions(context.Background())
	pb, _ := b.GetPositions(context.Background())
	if len(pa) != 0 || len(pb) != 1 {
		t.Fatalf("mock must trade acct-b only: a=%+v b=%+v", pa, pb)
	}
	for _, p := range pb {
		if p.Symbol != "BTC/USDT" {
			t.Fatalf("mock traded unauthorized symbol: %+v", p)
		}
	}
}

// The scoped system prompt names only the run's venue and symbols.
func TestScopedPromptExcludesOtherAccounts(t *testing.T) {
	ag, _, _ := twoAccounts(t)
	ctx := WithScope(context.Background(), Scope{ExperimentID: "A", Venue: "acct-a", Symbols: []string{"BTC/USDT"}})
	p := ag.context.BuildSystemPrompt(ctx)
	if strings.Contains(p, "acct-b") || strings.Contains(p, "ETH/USDT") {
		t.Fatalf("scoped prompt leaks other account or watchlist:\n%s", p)
	}
}
