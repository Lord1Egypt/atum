// internal/agent/context.go
package agent

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/Lord1Egypt/atum/internal/adapter"
	"github.com/Lord1Egypt/atum/internal/config"
	"github.com/Lord1Egypt/atum/internal/execution"
	"github.com/Lord1Egypt/atum/internal/memory"
	"github.com/Lord1Egypt/atum/internal/risk"
)

// ContextBuilder gathers real-time data and builds the system prompt.
type ContextBuilder struct {
	cfg              *config.Config
	adapters         map[string]adapter.TradingAdapter
	riskEngine       *risk.Engine
	memory           *memory.Store
	subAgentInsights map[string]insight // eventType -> latest insight
	insightsMu       sync.RWMutex
	now              func() time.Time
}

type insight struct {
	text string
	at   time.Time
}

// Sub-agent insights older than insightMaxAge are dropped from the prompt;
// each is capped at insightMaxChars.
const (
	insightMaxAge   = 30 * time.Minute
	insightMaxChars = 1500
)

// NewContextBuilder creates a context builder with access to all data sources.
func NewContextBuilder(cfg *config.Config, adapters map[string]adapter.TradingAdapter, riskEngine *risk.Engine, mem *memory.Store) *ContextBuilder {
	return &ContextBuilder{
		cfg:              cfg,
		adapters:         adapters,
		riskEngine:       riskEngine,
		memory:           mem,
		subAgentInsights: make(map[string]insight),
		now:              time.Now,
	}
}

// writeInsights adds fresh sub-agent insights in a stable order, with their
// age, labeled as model-generated hypotheses rather than facts.
func (cb *ContextBuilder) writeInsights(b *strings.Builder) {
	cb.insightsMu.RLock()
	defer cb.insightsMu.RUnlock()
	now := cb.now()
	keys := make([]string, 0, len(cb.subAgentInsights))
	for k, v := range cb.subAgentInsights {
		if now.Sub(v.at) <= insightMaxAge {
			keys = append(keys, k)
		}
	}
	if len(keys) == 0 {
		return
	}
	sort.Strings(keys)
	b.WriteString("## AI Sub-Agent Insights\nModel-generated analyses from ATUM sub-agents: hypotheses to verify with tools, not facts.\n")
	for _, k := range keys {
		v := cb.subAgentInsights[k]
		fmt.Fprintf(b, "### %s (%s ago)\n%s\n\n", k, now.Sub(v.at).Round(time.Second), v.text)
	}
}

// SetSubAgentInsight stores or updates a sub-agent insight keyed by event type.
// These insights are included in the system prompt built by BuildSystemPrompt.
func (cb *ContextBuilder) SetSubAgentInsight(eventType, text string) {
	cb.insightsMu.Lock()
	defer cb.insightsMu.Unlock()
	if len(text) > insightMaxChars {
		text = text[:insightMaxChars] + "..."
	}
	cb.subAgentInsights[eventType] = insight{text: text, at: cb.now()}
}

// BuildSystemPrompt creates a rich system prompt with real-time trading context.
func (cb *ContextBuilder) BuildSystemPrompt(ctx context.Context) string {
	var b strings.Builder

	b.WriteString(`You are Atum, an artificial market research agent operating inside a market simulation. Market data may come from real venues, but every order, position and balance you manage is fictional. Orders are accepted only by ATUM virtual venues; external exchanges are read-only data sources and will reject order requests.

## Your Capabilities
- Fetch real-time prices, candles, order books from connected exchanges
- Run technical analysis (RSI, SMA, EMA, MACD, Bollinger Bands)
- Check risk limits before placing trades
- Calculate optimal position sizes
- Place, cancel, and monitor fictional orders on virtual venues
- View account balances and open positions

## Rules
1. ALWAYS use get_price or analyze_market to check current data before giving trading advice
2. Run risk_check to preview an order; the execution gateway enforces risk limits independently and may still reject it
3. Be specific with numbers — don't guess prices, fetch them
4. When analyzing a market, use analyze_market for technical indicators
5. Warn the user about risks. Never guarantee profits
6. If the user asks "how is BTC doing", fetch the price and run analysis — don't respond with generic text
7. For order placement: confirm with the user before executing unless they explicitly say "execute" or "place"
8. Present data in a clear, structured format

`)

	scope, scoped := ScopeFrom(ctx)

	// Add connected exchanges. A scoped run sees its own account and the
	// read-only external venues, never other fictional accounts.
	b.WriteString("## Connected Exchanges\n")
	if len(cb.adapters) == 0 {
		b.WriteString("No exchanges configured. User needs to run: atum exchange add binance\n")
	} else {
		for _, name := range sortedKeys(cb.adapters) {
			adp := cb.adapters[name]
			if scoped && execution.IsVirtual(adp) && name != scope.Venue {
				continue
			}
			status := "disconnected"
			if adp.IsConnected() {
				status = "connected"
			}
			caps := adp.Capabilities()
			role := "read-only market data"
			if execution.IsVirtual(adp) {
				role = "virtual venue, accepts fictional orders"
			}
			b.WriteString(fmt.Sprintf("- **%s** (%s, %s) — websocket:%v, futures:%v, margin:%v\n",
				name, status, role, caps.WebSocket, caps.Futures, caps.Margin))
		}
	}
	b.WriteString("\n")

	// Add risk settings
	if cb.riskEngine != nil {
		limits := cb.riskEngine.GetLimits()
		b.WriteString(fmt.Sprintf(`## Risk Settings
- Max position size: %.0f%% of balance
- Max risk per trade: %.1f%%
- Max daily loss: %.0f%%
- Max open positions: %d
- Max total exposure: %.0f%%
- Max order size: $%.0f

`, limits.MaxPositionSizePct*100, limits.MaxRiskPerTradePct*100,
			limits.MaxDailyLossPct*100, limits.MaxOpenPositions,
			limits.MaxTotalExposurePct*100, limits.MaxOrderSize))
	}

	// Add live portfolio snapshot (quick, non-blocking)
	cb.addPortfolioSnapshot(ctx, &b)

	// Add watchlist
	watchlist := cb.cfg.Agent.Watchlist
	if scoped {
		watchlist = scope.Symbols
	}
	if len(watchlist) > 0 {
		b.WriteString("## Watchlist\n")
		b.WriteString(strings.Join(watchlist, ", "))
		b.WriteString("\n\n")
	}

	// Global trade memory belongs to interactive use; a scoped experiment
	// run only sees its own account and its own event history.
	if !scoped {
		cb.addMemoryContext(&b)
	}

	// Sub-agent insights are global and time-varying; experiment runs do not
	// see them, so runs stay comparable and isolated.
	if !scoped {
		cb.writeInsights(&b)
	}

	b.WriteString(fmt.Sprintf("## Current Time\n%s UTC\n", time.Now().UTC().Format("2006-01-02 15:04:05")))

	return b.String()
}

// maxSnapshotVenues bounds how many venues are summarized in one prompt.
const maxSnapshotVenues = 5

// addPortfolioSnapshot summarizes every connected venue in a stable order,
// virtual (fictional) venues first. Previously only one venue, picked by
// random map order, was shown.
func (cb *ContextBuilder) addPortfolioSnapshot(ctx context.Context, b *strings.Builder) {
	names := sortedKeys(cb.adapters)
	sort.SliceStable(names, func(i, j int) bool {
		return execution.IsVirtual(cb.adapters[names[i]]) && !execution.IsVirtual(cb.adapters[names[j]])
	})
	scope, scoped := ScopeFrom(ctx)
	shown := 0
	for _, name := range names {
		adp := cb.adapters[name]
		if scoped && name != scope.Venue {
			continue // account-sensitive: only the run's own account
		}
		if !adp.IsConnected() || shown >= maxSnapshotVenues {
			continue
		}
		shown++
		label := name
		if name != "" {
			label = strings.ToUpper(name[:1]) + name[1:]
		}
		if execution.IsVirtual(adp) {
			label += " (fictional account)"
		} else {
			label += " (read-only external)"
		}

		// Balances (with short timeout)
		subCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
		balances, err := adp.GetBalances(subCtx)
		cancel()
		if err == nil && len(balances) > 0 {
			b.WriteString(fmt.Sprintf("## %s Balances\n", label))
			totalUSD := 0.0
			for _, bal := range balances {
				if bal.Total > 0.01 {
					b.WriteString(fmt.Sprintf("- %s: %.4f (free: %.4f, locked: %.4f)\n",
						bal.Asset, bal.Total, bal.Free, bal.Locked))
					if bal.Asset == "USDT" || bal.Asset == "BUSD" || bal.Asset == "USDC" {
						totalUSD += bal.Total
					}
				}
			}
			if totalUSD > 0 {
				b.WriteString(fmt.Sprintf("- **Stablecoin total: $%.2f**\n", totalUSD))
			}
			b.WriteString("\n")
		}

		// Positions
		subCtx2, cancel2 := context.WithTimeout(ctx, 3*time.Second)
		positions, err := adp.GetPositions(subCtx2)
		cancel2()
		if err == nil && len(positions) > 0 {
			b.WriteString(fmt.Sprintf("## %s Open Positions\n", label))
			totalPnL := 0.0
			for _, pos := range positions {
				b.WriteString(fmt.Sprintf("- %s %s %.4f @ $%.2f (now $%.2f, PnL: $%.2f)\n",
					pos.Symbol, pos.Side, pos.Size, pos.EntryPrice, pos.CurrentPrice, pos.PnL))
				totalPnL += pos.PnL
			}
			b.WriteString(fmt.Sprintf("- **Total unrealized PnL: $%.2f**\n\n", totalPnL))
		}
	}
}

func (cb *ContextBuilder) addMemoryContext(b *strings.Builder) {
	if cb.memory == nil {
		return
	}

	// Recent trade history
	episodes, err := cb.memory.QueryEpisodes("", 5)
	if err == nil && len(episodes) > 0 {
		b.WriteString("## Recent Trade History\n")
		for _, ep := range episodes {
			outcome := "win"
			if ep.PnL < 0 {
				outcome = "loss"
			}
			b.WriteString(fmt.Sprintf("- %s %s %s: PnL $%.2f (%s) — %s\n",
				ep.OpenedAt.Format("Jan 02"), ep.Symbol, ep.Side, ep.PnL, outcome, ep.Reasoning))
		}
		b.WriteString("\n")
	}

	// Learned rules
	rules, err := cb.memory.QueryRules("", 5)
	if err == nil && len(rules) > 0 {
		b.WriteString("## Learned Trading Rules\n")
		for _, r := range rules {
			b.WriteString(fmt.Sprintf("- [%.0f%% confidence] %s\n", r.Confidence*100, r.Content))
		}
		b.WriteString("\n")
	}
}
