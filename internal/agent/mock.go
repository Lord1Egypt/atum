package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"sync/atomic"

	"github.com/Lord1Egypt/atum/internal/adapter"
	"github.com/Lord1Egypt/atum/internal/execution"
)

// mockRunSeq makes tool-call IDs (and therefore order idempotency keys)
// unique per scripted run.
var mockRunSeq atomic.Int64

// runMock is the offline scripted provider ("mock/fixture-agent"). It makes no
// network call: it runs a fixed tool sequence through the real tool registry
// and execution gateway against the first virtual venue, so offline demos and
// CI exercise the same boundary a real model would.
func (a *Agent) runMock(ctx context.Context, model string, messages []Message) (*Response, error) {
	venue := ""
	for _, name := range sortedKeys(a.tools.adapters) {
		if isVirtualVenue(a.tools.adapters[name]) {
			venue = name
			break
		}
	}
	if venue == "" {
		return nil, fmt.Errorf("mock provider: no virtual venue configured")
	}
	symbol := ""
	if len(a.cfg.Agent.Watchlist) > 0 {
		symbol = a.cfg.Agent.Watchlist[0]
	}
	if symbol == "" {
		return nil, fmt.Errorf("mock provider: agent.watchlist is empty")
	}
	if sc, ok := ScopeFrom(ctx); ok && len(sc.Symbols) > 0 {
		venue, symbol = sc.Venue, sc.Symbols[0]
	}

	run := mockRunSeq.Add(1)
	var used []ToolCall
	var out strings.Builder
	fmt.Fprintf(&out, "Scripted mock agent (no model inference). Venue %s, symbol %s.\n\n", venue, symbol)

	call := func(name string, input map[string]any) ToolResult {
		tc := ToolCall{ID: fmt.Sprintf("mock-%d-%d", run, len(used)+1), Name: name, Input: input}
		used = append(used, tc)
		res := a.tools.Execute(ctx, tc)
		status := "ok"
		if res.IsError {
			status = "error"
		}
		fmt.Fprintf(&out, "- %s (%s): %s\n", name, status, truncate(res.Content, 300))
		return res
	}

	call("get_balances", map[string]any{"exchange": venue})
	priceRes := call("get_price", map[string]any{"exchange": venue, "symbol": symbol})
	if !priceRes.IsError {
		var p struct {
			Ask float64 `json:"ask"`
		}
		if json.Unmarshal([]byte(priceRes.Content), &p) == nil && p.Ask > 0 {
			// A deliberately small fictional order: 1% of 10,000 quote units at the ask.
			size := float64(int64(100/p.Ask*1e6)) / 1e6
			call("place_order", map[string]any{"exchange": venue, "symbol": symbol, "side": "BUY", "type": "MARKET", "size": size})
		}
	}
	call("get_positions", map[string]any{"exchange": venue})

	return &Response{Content: out.String(), Model: "mock/" + model, ToolsUsed: used, Usage: &Usage{}}, nil
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "..."
}

func isVirtualVenue(adp adapter.TradingAdapter) bool { return execution.IsVirtual(adp) }

func sortedKeys(m map[string]adapter.TradingAdapter) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}
