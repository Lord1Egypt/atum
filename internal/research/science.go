package research

import (
	"context"
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/Lord1Egypt/atum/internal/adapter"
	"github.com/Lord1Egypt/atum/internal/backtest"
)

// DefaultAlpha is the family-wise significance level for selection.
const DefaultAlpha = 0.05

// Metrics are risk-adjusted statistics of one run, computed from its
// per-bar equity curve. Annualization uses BarsPerYear (see Manifest).
type Metrics struct {
	AnnualizedReturnPct float64 `json:"annualized_return_pct"`
	AnnualizedVolPct    float64 `json:"annualized_volatility_pct"`
	// SharpeAnnualized assumes a zero risk-free rate.
	SharpeAnnualized float64 `json:"sharpe_annualized"`
	// ExcessVsBuyHoldPct is the run's return minus buy-and-hold's return in
	// the same window, in percentage points.
	ExcessVsBuyHoldPct float64 `json:"excess_vs_buy_and_hold_pct"`
	// TStat and PValue test mean per-bar return > 0 (one-sided, normal
	// approximation). PValueHolm is the Holm-Bonferroni adjusted p-value
	// across all candidates tested on the same window.
	TStat      float64 `json:"t_stat"`
	PValue     float64 `json:"p_value"`
	PValueHolm float64 `json:"p_value_holm,omitempty"`
}

// Manifest identifies the dataset and the assumptions of a report.
type Manifest struct {
	Source      string    `json:"source,omitempty"`
	Symbol      string    `json:"symbol"`
	Timeframe   string    `json:"timeframe"`
	From        time.Time `json:"from"`
	To          time.Time `json:"to"`
	Bars        int       `json:"bars"`
	SHA256      string    `json:"sha256"`
	BarsPerYear float64   `json:"bars_per_year"`
	// Annualization states how BarsPerYear was obtained.
	Annualization string `json:"annualization"`
	// Deterministic is true: no randomness is used anywhere in an evaluation.
	Deterministic bool `json:"deterministic"`
}

// barsPerYear assumes continuous 24/7 trading (crypto). Markets with
// sessions (FX, equities) must set Config.BarsPerYear explicitly.
func barsPerYear(tf string) (float64, error) {
	if len(tf) < 2 {
		return 0, fmt.Errorf("research: unknown timeframe %q", tf)
	}
	n, err := strconv.Atoi(tf[:len(tf)-1])
	if err != nil || n <= 0 {
		return 0, fmt.Errorf("research: unknown timeframe %q", tf)
	}
	var d time.Duration
	switch tf[len(tf)-1] {
	case 'm':
		d = time.Duration(n) * time.Minute
	case 'h':
		d = time.Duration(n) * time.Hour
	case 'd':
		d = time.Duration(n) * 24 * time.Hour
	case 'w':
		d = time.Duration(n) * 7 * 24 * time.Hour
	default:
		return 0, fmt.Errorf("research: unknown timeframe %q", tf)
	}
	return float64(365.25*24*time.Hour) / float64(d), nil
}

// barReturns are simple per-bar returns of an equity curve.
func barReturns(eq []backtest.EquityPoint) []float64 {
	out := make([]float64, 0, len(eq))
	for i := 1; i < len(eq); i++ {
		if eq[i-1].Equity > 0 {
			out = append(out, eq[i].Equity/eq[i-1].Equity-1)
		}
	}
	return out
}

func meanStd(x []float64) (float64, float64) {
	if len(x) == 0 {
		return 0, 0
	}
	var m float64
	for _, v := range x {
		m += v
	}
	m /= float64(len(x))
	if len(x) < 2 {
		return m, 0
	}
	var s float64
	for _, v := range x {
		s += (v - m) * (v - m)
	}
	return m, math.Sqrt(s / float64(len(x)-1))
}

// metricsFor computes annualized metrics and the one-sided t-test from an
// equity curve. A curve with no variation gets t = 0 and p = 1 (no
// evidence), never an infinite statistic.
func metricsFor(eq []backtest.EquityPoint, totalReturnPct, bpy float64) Metrics {
	r := barReturns(eq)
	m, s := meanStd(r)
	var out Metrics
	if n := float64(len(r)); n > 0 {
		growth := 1 + totalReturnPct/100
		if growth > 0 {
			out.AnnualizedReturnPct = (math.Pow(growth, bpy/n) - 1) * 100
		} else {
			out.AnnualizedReturnPct = -100
		}
	}
	out.AnnualizedVolPct = s * math.Sqrt(bpy) * 100
	out.PValue = 1
	// A deviation below floating-point precision is no variation: it must
	// not yield an astronomically large test statistic.
	if s > 1e-12*math.Max(1, math.Abs(m)) && s > 1e-15 {
		out.SharpeAnnualized = m / s * math.Sqrt(bpy)
		out.TStat = m / (s / math.Sqrt(float64(len(r))))
		out.PValue = 1 - normalCDF(out.TStat)
	}
	return out
}

func normalCDF(x float64) float64 { return 0.5 * math.Erfc(-x/math.Sqrt2) }

// holm returns Holm-Bonferroni adjusted p-values in the input order.
func holm(p []float64) []float64 {
	idx := make([]int, len(p))
	for i := range idx {
		idx[i] = i
	}
	sort.SliceStable(idx, func(a, b int) bool { return p[idx[a]] < p[idx[b]] })
	adj := make([]float64, len(p))
	prev := 0.0
	for rank, i := range idx {
		v := math.Min(1, float64(len(p)-rank)*p[i])
		if v < prev {
			v = prev
		}
		adj[i], prev = v, v
	}
	return adj
}

// Fold is one walk-forward step: selection on Train, evaluation on Test.
type Fold struct {
	Index        int       `json:"index"`
	TrainFrom    time.Time `json:"train_from"`
	TrainTo      time.Time `json:"train_to"`
	TestFrom     time.Time `json:"test_from"`
	TestTo       time.Time `json:"test_to"`
	Selected     string    `json:"selected"`
	TrainReturn  float64   `json:"train_return_pct"`
	TestReturn   float64   `json:"test_return_pct"`
	BuyHoldTest  float64   `json:"buy_and_hold_test_return_pct"`
	ExcessVsHold float64   `json:"excess_vs_buy_and_hold_pct"`
}

// WalkForward is the out-of-sample record of repeatedly selecting on past
// data and testing on the next block. It uses only data before the held-out
// window, which stays untouched.
type WalkForward struct {
	Mode               string  `json:"mode"` // anchored | rolling
	Folds              []Fold  `json:"folds"`
	CompoundedTestPct  float64 `json:"compounded_test_return_pct"`
	CompoundedHoldPct  float64 `json:"compounded_buy_and_hold_test_return_pct"`
	FoldsBeatingHold   int     `json:"folds_beating_buy_and_hold"`
	HeldOutUntouchedTo string  `json:"held_out_untouched"`
}

// walkForward splits the pre-held-out data into folds+1 equal blocks. In
// anchored mode fold i trains on blocks 0..i; in rolling mode on block i
// only. The strategy with the best positive train return is applied to the
// next block; with none, the fold stays flat (no-trade).
func walkForward(ctx context.Context, cfg Config, pre []adapter.Candle, strategies map[string]backtest.StrategyRunner, names []string, mode string, folds int) (WalkForward, error) {
	wf := WalkForward{Mode: mode}
	if folds < 1 {
		return wf, fmt.Errorf("research: walk-forward needs at least 1 fold")
	}
	block := len(pre) / (folds + 1)
	if block < cfg.MinBars {
		return wf, fmt.Errorf("research: walk-forward blocks of %d bars are below the minimum %d", block, cfg.MinBars)
	}
	test, hold := 1.0, 1.0
	for i := 0; i < folds; i++ {
		start := 0
		if mode == "rolling" {
			start = i * block
		}
		tr := pre[start : (i+1)*block]
		te := pre[(i+1)*block : (i+2)*block]
		f := Fold{Index: i, TrainFrom: tr[0].Timestamp, TrainTo: tr[len(tr)-1].Timestamp, TestFrom: te[0].Timestamp, TestTo: te[len(te)-1].Timestamp, Selected: NoTrade}
		for _, n := range names {
			if err := ctx.Err(); err != nil {
				return wf, err
			}
			r := runStrategy(ctx, cfg, tr, strategies[n], Run{Strategy: n})
			if r.Error == "" && r.ReturnPct > f.TrainReturn {
				f.Selected, f.TrainReturn = n, r.ReturnPct
			}
		}
		if f.Selected != NoTrade {
			f.TestReturn = runStrategy(ctx, cfg, te, strategies[f.Selected], Run{}).ReturnPct
		}
		f.BuyHoldTest = runStrategy(ctx, cfg, te, holdStrategy{}, Run{}).ReturnPct
		f.ExcessVsHold = f.TestReturn - f.BuyHoldTest
		if f.ExcessVsHold > 0 {
			wf.FoldsBeatingHold++
		}
		test *= 1 + f.TestReturn/100
		hold *= 1 + f.BuyHoldTest/100
		wf.Folds = append(wf.Folds, f)
	}
	wf.CompoundedTestPct = (test - 1) * 100
	wf.CompoundedHoldPct = (hold - 1) * 100
	return wf, nil
}

// Sensitivity is a strategy's held-out return under scaled trading costs.
type Sensitivity struct {
	CostMultiplier float64 `json:"cost_multiplier"`
	ReturnPct      float64 `json:"return_pct"`
}

func costSensitivity(ctx context.Context, cfg Config, c []adapter.Candle, s backtest.StrategyRunner) []Sensitivity {
	var out []Sensitivity
	for _, k := range []float64{0, 1, 2, 3} {
		scaled := cfg
		scaled.Costs.TakerFee *= k
		scaled.Costs.MakerFee *= k
		scaled.Costs.Slippage *= k
		out = append(out, Sensitivity{k, runStrategy(ctx, scaled, c, s, Run{}).ReturnPct})
	}
	return out
}

// CausalityViolation reports a strategy whose signal at some bar changed
// when only later bars changed: it reads data that was not yet observable.
type CausalityViolation struct {
	Strategy string `json:"strategy"`
	Bar      int    `json:"bar"`
	Detail   string `json:"detail"`
}

// CheckCausality evaluates each strategy on every prefix twice: once with
// the true future bars behind the prefix in memory and once with the
// future replaced by different prices. Any difference means the strategy
// looked beyond the prefix (for example through slice capacity). The
// backtest engine also hides the future (full slice expressions); this
// check catches strategies that bypass it in other ways, such as state.
func CheckCausality(strategies map[string]backtest.StrategyRunner, candles []adapter.Candle, step int) []CausalityViolation {
	if step < 1 {
		step = 1
	}
	// Two different futures, below and above the true one, so a strategy
	// that peeks cannot give the same answer for both by coincidence.
	var futures [][]adapter.Candle
	for _, k := range []float64{0.5, 1.5} {
		p := make([]adapter.Candle, len(candles))
		copy(p, candles)
		for i := range p {
			p[i].Close *= k
			p[i].High *= k
			p[i].Open *= k
			p[i].Low *= k
		}
		futures = append(futures, p)
	}
	names := make([]string, 0, len(strategies))
	for n := range strategies {
		names = append(names, n)
	}
	sort.Strings(names)
	var out []CausalityViolation
	for _, n := range names {
		s := strategies[n]
		if s == nil {
			continue // recorded as a failed run by Evaluate
		}
	bars:
		for i := 0; i < len(candles); i += step {
			// Same prefix, different futures behind it in memory.
			a := append(append([]adapter.Candle{}, candles[:i+1]...), candles[i+1:]...)
			sa := signalString(s.Evaluate("X", a[:i+1]))
			for _, f := range futures {
				b := append(append([]adapter.Candle{}, candles[:i+1]...), f[i+1:]...)
				if sb := signalString(s.Evaluate("X", b[:i+1])); sa != sb {
					out = append(out, CausalityViolation{n, i, fmt.Sprintf("signal %s with the true future, %s with an altered future", sa, sb)})
					break bars
				}
			}
		}
	}
	return out
}

func signalString(s *backtest.BacktestSignal) string {
	if s == nil {
		return "nil"
	}
	return fmt.Sprintf("%v/%v", s.Action, s.Reason)
}

func manifestFor(cfg Config, candles []adapter.Candle, hash string, bpy float64, explicit bool) Manifest {
	basis := "continuous 24/7 trading: 365.25 days per year divided by the bar duration"
	if explicit {
		basis = "set explicitly in the evaluation config"
	}
	return Manifest{Source: cfg.DatasetSource, Symbol: cfg.Symbol, Timeframe: cfg.Timeframe, From: candles[0].Timestamp,
		To: candles[len(candles)-1].Timestamp, Bars: len(candles), SHA256: hash, BarsPerYear: bpy, Annualization: basis, Deterministic: true}
}

func isBaseline(n string) bool { return strings.HasPrefix(n, "baseline:") }
