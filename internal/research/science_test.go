package research

import (
	"context"
	"math"
	"strings"
	"testing"
	"time"

	"github.com/Lord1Egypt/atum/internal/adapter"
	"github.com/Lord1Egypt/atum/internal/backtest"
)

func TestHolmBonferroni(t *testing.T) {
	got := holm([]float64{0.01, 0.04, 0.03, 0.005})
	want := []float64{0.03, 0.06, 0.06, 0.02}
	for i := range want {
		if math.Abs(got[i]-want[i]) > 1e-12 {
			t.Fatalf("holm %v want %v", got, want)
		}
	}
}

func TestAnnualization(t *testing.T) {
	if b, _ := barsPerYear("1h"); math.Abs(b-8766) > 1e-9 {
		t.Fatalf("1h bars per year %v", b)
	}
	if b, _ := barsPerYear("1d"); math.Abs(b-365.25) > 1e-9 {
		t.Fatalf("1d bars per year %v", b)
	}
	if _, err := barsPerYear("1x"); err == nil {
		t.Fatal("unknown timeframe accepted")
	}
	// 365 daily bars growing 10% in total annualize to about 10%.
	eq := make([]backtest.EquityPoint, 366)
	for i := range eq {
		eq[i].Equity = 100 * math.Pow(1.1, float64(i)/365)
	}
	m := metricsFor(eq, 10, 365)
	if math.Abs(m.AnnualizedReturnPct-10) > 0.01 || m.PValue != 1 || m.SharpeAnnualized != 0 {
		t.Fatalf("metrics %+v (a riskless curve has no variance: no test statistic)", m)
	}
}

// noisy alternates gains and losses with a tiny positive drift: positive
// returns that are not statistically distinguishable from noise.
func noisy(n int, drift float64) []float64 {
	s := make([]float64, n)
	for i := range s {
		if i%2 == 0 {
			s[i] = 3 + drift
		} else {
			s[i] = -3 + drift
		}
	}
	return s
}

// A small positive validation return that is not significant after the
// correction is not selected (R: multiple-testing control).
func TestInsignificantWinnerNotSelected(t *testing.T) {
	c := series(1000, append(append(noisy(60, 0), noisy(40, 1.0)...), noisy(40, 0)...))
	strats := map[string]backtest.StrategyRunner{"always_long": alwaysLong{}, "rsi": backtest.GetBuiltinStrategy("rsi"),
		"macd": backtest.GetBuiltinStrategy("macd"), "momentum": backtest.GetBuiltinStrategy("momentum")}
	r, err := Evaluate(context.Background(), cfg(), c, strats)
	if err != nil {
		t.Fatal(err)
	}
	if r.Trials != 4 {
		t.Fatalf("trials %d", r.Trials)
	}
	if v := find(r, "always_long", Validation).ReturnPct; v <= 0 {
		t.Fatalf("fixture must give always_long a positive validation return, got %.4f%%", v)
	}
	if r.Selected != "" || !strings.Contains(r.SelectedReason, "Holm") {
		t.Fatalf("selected %q: %s", r.Selected, r.SelectedReason)
	}
	m := find(r, "always_long", Validation).Metrics
	if m == nil || m.PValueHolm < m.PValue || m.PValue <= DefaultAlpha {
		t.Fatalf("expected an insignificant positive winner with adjusted p >= raw p: %+v", m)
	}
}

// Walk-forward folds are chronological, never touch the held-out window,
// and a clear trend selected on validation reports cost sensitivity.
func TestWalkForwardAndSensitivity(t *testing.T) {
	c := series(100, repeat(0.5, 300))
	r, err := Evaluate(context.Background(), cfg(), c, map[string]backtest.StrategyRunner{"always_long": alwaysLong{}})
	if err != nil {
		t.Fatal(err)
	}
	if len(r.WalkForward) != 2 {
		t.Fatalf("walk-forward runs %d (%v)", len(r.WalkForward), r.Caveats)
	}
	heldFrom := r.Windows[2].From
	for _, wf := range r.WalkForward {
		if len(wf.Folds) != 4 {
			t.Fatalf("%s folds %d", wf.Mode, len(wf.Folds))
		}
		for i, f := range wf.Folds {
			if !f.TestFrom.After(f.TrainTo) || !f.TestTo.Before(heldFrom) {
				t.Fatalf("%s fold %d leaks: %+v (held-out from %s)", wf.Mode, i, f, heldFrom)
			}
			if wf.Mode == "anchored" && !f.TrainFrom.Equal(c[0].Timestamp) {
				t.Fatalf("anchored fold %d does not start at the beginning", i)
			}
		}
	}
	if r.Selected != "always_long" || len(r.Sensitivity) != 4 {
		t.Fatalf("selected %q sensitivity %+v (%s)", r.Selected, r.Sensitivity, r.SelectedReason)
	}
	for i := 1; i < len(r.Sensitivity); i++ {
		if r.Sensitivity[i].ReturnPct >= r.Sensitivity[i-1].ReturnPct {
			t.Fatalf("higher costs must lower the return: %+v", r.Sensitivity)
		}
	}
	if r.Manifest.SHA256 != r.DatasetSHA256 || r.Manifest.Bars != 300 || !r.Manifest.Deterministic || r.Manifest.BarsPerYear != 8766 {
		t.Fatalf("manifest %+v", r.Manifest)
	}
}

// peeker reads beyond its slice through the backing array's capacity.
type peeker struct{}

func (peeker) Evaluate(_ string, c []adapter.Candle) *backtest.BacktestSignal {
	full := c[:cap(c)]
	if len(full) > len(c) && full[len(c)].Close > c[len(c)-1].Close {
		return &backtest.BacktestSignal{Action: backtest.ActionBuy, Reason: "future up"}
	}
	return &backtest.BacktestSignal{Action: backtest.ActionHold}
}

// Look-ahead is detected by the causality check, and the backtest engine
// does not let a strategy see the future through slice capacity.
func TestLookAheadDetectedAndBlocked(t *testing.T) {
	c := series(100, repeat(0.5, 120))
	v := CheckCausality(map[string]backtest.StrategyRunner{"peeker": peeker{}, "rsi": backtest.GetBuiltinStrategy("rsi"),
		"macd": backtest.GetBuiltinStrategy("macd"), "momentum": backtest.GetBuiltinStrategy("momentum"),
		"meanrevert": backtest.GetBuiltinStrategy("meanrevert")}, c, 1)
	if len(v) != 1 || v[0].Strategy != "peeker" {
		t.Fatalf("violations %+v", v)
	}
	res, err := (&backtest.Engine{}).Run(context.Background(), backtest.BacktestConfig{Symbol: "X", Timeframe: "1h", Capital: 10000,
		From: c[0].Timestamp, To: c[len(c)-1].Timestamp, TradeSize: 1}, c, peeker{})
	if err != nil {
		t.Fatal(err)
	}
	if res.TotalTrades != 0 {
		t.Fatalf("the engine let a strategy read future bars: %d trades", res.TotalTrades)
	}
	_ = time.Now
}
