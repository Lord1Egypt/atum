// Package research runs controlled, reproducible strategy comparisons on the
// causal backtest engine: chronological train/validation/held-out windows,
// mandatory no-trade and buy-and-hold baselines, selection on validation
// only, and every run retained. Results describe fictional historical
// simulations, not predictions.
package research

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"math"
	"sort"
	"strings"
	"time"

	"github.com/Lord1Egypt/atum/internal/adapter"
	"github.com/Lord1Egypt/atum/internal/backtest"
)

// Window names, in chronological order.
const (
	Train      = "train"
	Validation = "validation"
	HeldOut    = "held_out"
)

// Baseline strategy names, always included.
const (
	NoTrade    = "baseline:no_trade"
	BuyAndHold = "baseline:buy_and_hold"
)

// Config declares an evaluation before it runs.
type Config struct {
	Symbol    string                  `json:"symbol"`
	Timeframe string                  `json:"timeframe"`
	Capital   float64                 `json:"capital"`
	Splits    [3]float64              `json:"splits"` // train, validation, held-out fractions
	MinBars   int                     `json:"min_bars_per_window"`
	Costs     backtest.BacktestConfig `json:"-"`
}

// Run is one strategy on one window.
type Run struct {
	Strategy    string    `json:"strategy"`
	Window      string    `json:"window"`
	From        time.Time `json:"from"`
	To          time.Time `json:"to"`
	Bars        int       `json:"bars"`
	ReturnPct   float64   `json:"return_pct"`
	MaxDrawdown float64   `json:"max_drawdown"`
	Trades      int       `json:"trades"`
	WinRate     float64   `json:"win_rate"`
	Sharpe      float64   `json:"sharpe"`
	Error       string    `json:"error,omitempty"`
}

// Report is the full, reproducible outcome.
type Report struct {
	DatasetSHA256 string   `json:"dataset_sha256"`
	Config        Config   `json:"config"`
	FillTiming    string   `json:"fill_timing"`
	Costs         string   `json:"costs"`
	Windows       []Window `json:"windows"`
	Runs          []Run    `json:"runs"`
	// Selected is the best strategy by validation return; its held-out run
	// is the honest out-of-sample estimate. Empty when nothing beat no-trade.
	Selected       string   `json:"selected,omitempty"`
	SelectedReason string   `json:"selected_reason"`
	Caveats        []string `json:"caveats"`
}

// Window is a contiguous slice of the dataset.
type Window struct {
	Name string    `json:"name"`
	From time.Time `json:"from"`
	To   time.Time `json:"to"`
	Bars int       `json:"bars"`
}

// DefaultSplits are 60% train, 20% validation, 20% held-out.
var DefaultSplits = [3]float64{0.6, 0.2, 0.2}

// Evaluate runs every strategy plus the baselines on each window. Candles
// must be sorted by time; they are not modified.
func Evaluate(ctx context.Context, cfg Config, candles []adapter.Candle, strategies map[string]backtest.StrategyRunner) (*Report, error) {
	if cfg.Splits == ([3]float64{}) {
		cfg.Splits = DefaultSplits
	}
	if cfg.MinBars == 0 {
		cfg.MinBars = 30
	}
	sum := cfg.Splits[0] + cfg.Splits[1] + cfg.Splits[2]
	if math.Abs(sum-1) > 1e-9 || cfg.Splits[0] <= 0 || cfg.Splits[1] <= 0 || cfg.Splits[2] <= 0 {
		return nil, fmt.Errorf("research: splits must be positive and sum to 1")
	}
	if !(cfg.Capital > 0) {
		return nil, fmt.Errorf("research: capital must be positive")
	}
	for i := 1; i < len(candles); i++ {
		if !candles[i].Timestamp.After(candles[i-1].Timestamp) {
			return nil, fmt.Errorf("research: candles must be strictly increasing in time (index %d)", i)
		}
	}
	n := len(candles)
	cut1 := int(float64(n) * cfg.Splits[0])
	cut2 := cut1 + int(float64(n)*cfg.Splits[1])
	parts := []struct {
		name string
		c    []adapter.Candle
	}{{Train, candles[:cut1]}, {Validation, candles[cut1:cut2]}, {HeldOut, candles[cut2:]}}
	for _, p := range parts {
		if len(p.c) < cfg.MinBars {
			return nil, fmt.Errorf("research: %s window has %d bars, need at least %d", p.name, len(p.c), cfg.MinBars)
		}
	}

	rep := &Report{
		DatasetSHA256: datasetHash(candles),
		Config:        cfg,
		FillTiming:    backtest.FillTiming,
		Costs: fmt.Sprintf("taker fee %.4f, maker fee %.4f, slippage %.4f per side",
			cfg.Costs.TakerFee, cfg.Costs.MakerFee, cfg.Costs.Slippage),
		Caveats: []string{
			"Fictional historical simulation; not a prediction of future results.",
			"Each window starts flat with fresh capital; indicators warm up inside the window.",
			"Selection uses validation only; held-out results of non-selected strategies are shown for completeness, not for choosing.",
		},
	}
	for _, p := range parts {
		rep.Windows = append(rep.Windows, Window{p.name, p.c[0].Timestamp, p.c[len(p.c)-1].Timestamp, len(p.c)})
	}

	names := make([]string, 0, len(strategies))
	for name := range strategies {
		names = append(names, name)
	}
	sort.Strings(names)
	names = append([]string{NoTrade, BuyAndHold}, names...)

	for _, p := range parts {
		for _, name := range names {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			run := Run{Strategy: name, Window: p.name, From: p.c[0].Timestamp, To: p.c[len(p.c)-1].Timestamp, Bars: len(p.c)}
			switch name {
			case NoTrade:
				// Flat: no exposure, no costs.
			case BuyAndHold:
				run = runStrategy(ctx, cfg, p.c, holdStrategy{}, run)
			default:
				run = runStrategy(ctx, cfg, p.c, strategies[name], run)
			}
			rep.Runs = append(rep.Runs, run)
		}
	}

	best, bestRet := "", 0.0 // must beat no-trade (0%) on validation
	for _, r := range rep.Runs {
		if r.Window == Validation && r.Error == "" && r.Strategy != NoTrade && r.Strategy != BuyAndHold && r.ReturnPct > bestRet {
			best, bestRet = r.Strategy, r.ReturnPct
		}
	}
	if best == "" {
		rep.SelectedReason = "no candidate strategy had a positive validation return after costs; no-trade is preferred"
	} else {
		rep.Selected = best
		rep.SelectedReason = fmt.Sprintf("highest validation return (%.2f%%); judge it by its held-out run", bestRet)
	}
	return rep, nil
}

func runStrategy(ctx context.Context, cfg Config, c []adapter.Candle, s backtest.StrategyRunner, run Run) Run {
	bc := cfg.Costs
	bc.Symbol, bc.Timeframe, bc.Capital = cfg.Symbol, cfg.Timeframe, cfg.Capital
	bc.From, bc.To = c[0].Timestamp, c[len(c)-1].Timestamp
	bc.TradeSize = backtest.DefaultTradeSize(cfg.Capital, c)
	if s == nil {
		run.Error = "unknown strategy"
		return run
	}
	if _, ok := s.(holdStrategy); ok {
		// Buy-and-hold invests the whole capital less a cost buffer.
		bc.TradeSize = cfg.Capital * 0.98 / c[0].Close
	}
	res, err := (&backtest.Engine{}).Run(ctx, bc, c, s)
	if err != nil {
		run.Error = err.Error()
		return run
	}
	run.ReturnPct = res.TotalReturn
	run.MaxDrawdown = res.MaxDrawdown
	run.Trades = res.TotalTrades
	run.WinRate = res.WinRate
	run.Sharpe = res.SharpeRatio
	return run
}

// holdStrategy buys on the first bar and never sells; the engine closes the
// position at the end of the window.
type holdStrategy struct{}

func (holdStrategy) Evaluate(_ string, c []adapter.Candle) *backtest.BacktestSignal {
	if len(c) == 1 {
		return &backtest.BacktestSignal{Action: backtest.ActionBuy}
	}
	return &backtest.BacktestSignal{Action: backtest.ActionHold}
}

// datasetHash fingerprints the exact candles used (time and OHLCV).
func datasetHash(c []adapter.Candle) string {
	h := sha256.New()
	buf := make([]byte, 8)
	for _, k := range c {
		binary.BigEndian.PutUint64(buf, uint64(k.Timestamp.UnixNano()))
		h.Write(buf)
		for _, v := range []float64{k.Open, k.High, k.Low, k.Close, k.Volume} {
			binary.BigEndian.PutUint64(buf, math.Float64bits(v))
			h.Write(buf)
		}
	}
	return hex.EncodeToString(h.Sum(nil))
}

// Strategies resolves built-in strategy names. Unknown names are an error;
// an empty list means all built-ins.
func Strategies(names []string) (map[string]backtest.StrategyRunner, error) {
	if len(names) == 0 {
		names = backtest.BuiltinStrategies
	}
	out := map[string]backtest.StrategyRunner{}
	for _, n := range names {
		n = strings.TrimSpace(n)
		s := backtest.GetBuiltinStrategy(n)
		if s == nil {
			return nil, fmt.Errorf("unknown strategy %q (built-in: %s)", n, strings.Join(backtest.BuiltinStrategies, ", "))
		}
		out[n] = s
	}
	return out, nil
}

// DefaultCosts returns the shared cost model.
func DefaultCosts() backtest.BacktestConfig {
	return backtest.BacktestConfig{MakerFee: backtest.DefaultMakerFee, TakerFee: backtest.DefaultTakerFee, Slippage: backtest.DefaultSlippage}
}
