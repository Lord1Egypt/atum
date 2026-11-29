package research

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/Lord1Egypt/atum/internal/adapter"
	"github.com/Lord1Egypt/atum/internal/backtest"
)

// series builds hourly candles whose close follows the given per-bar steps.
func series(start float64, steps []float64) []adapter.Candle {
	out := make([]adapter.Candle, len(steps))
	p := start
	t0 := time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC)
	for i, s := range steps {
		o := p
		p += s
		out[i] = adapter.Candle{Open: o, High: max(o, p) + 0.1, Low: min(o, p) - 0.1, Close: p, Volume: 1, Timestamp: t0.Add(time.Duration(i) * time.Hour)}
	}
	return out
}

func repeat(v float64, n int) []float64 {
	s := make([]float64, n)
	for i := range s {
		s[i] = v
	}
	return s
}

// alwaysLong buys on the first bar of each window and holds.
type alwaysLong struct{}

func (alwaysLong) Evaluate(_ string, c []adapter.Candle) *backtest.BacktestSignal {
	if len(c) == 1 {
		return &backtest.BacktestSignal{Action: backtest.ActionBuy}
	}
	return &backtest.BacktestSignal{Action: backtest.ActionHold}
}

func cfg() Config {
	return Config{Symbol: "X", Timeframe: "1h", Capital: 10000, MinBars: 10,
		Costs: backtest.BacktestConfig{TakerFee: backtest.DefaultTakerFee, MakerFee: backtest.DefaultMakerFee, Slippage: backtest.DefaultSlippage}}
}

func find(r *Report, strategy, window string) Run {
	for _, x := range r.Runs {
		if x.Strategy == strategy && x.Window == window {
			return x
		}
	}
	return Run{}
}

func TestWindowsBaselinesAndDeterminism(t *testing.T) {
	c := series(100, append(append(repeat(0.1, 60), repeat(-0.2, 20)...), repeat(0.3, 20)...))
	strats := map[string]backtest.StrategyRunner{"always_long": alwaysLong{}, "momentum": backtest.GetBuiltinStrategy("momentum")}
	a, err := Evaluate(context.Background(), cfg(), c, strats)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := Evaluate(context.Background(), cfg(), c, strats)
	ja, _ := json.Marshal(a)
	jb, _ := json.Marshal(b)
	if string(ja) != string(jb) {
		t.Fatal("same inputs must give identical reports")
	}
	if len(a.Windows) != 3 || a.Windows[0].Bars != 60 || a.Windows[1].Bars != 20 || a.Windows[2].Bars != 20 {
		t.Fatalf("windows %+v", a.Windows)
	}
	for i := 1; i < 3; i++ {
		if !a.Windows[i].From.After(a.Windows[i-1].To) {
			t.Fatalf("windows overlap: %+v", a.Windows)
		}
	}
	for _, w := range []string{Train, Validation, HeldOut} {
		if r := find(a, NoTrade, w); r.ReturnPct != 0 || r.Trades != 0 {
			t.Fatalf("no-trade baseline in %s: %+v", w, r)
		}
		if r := find(a, BuyAndHold, w); r.Trades != 1 {
			t.Fatalf("buy-and-hold baseline in %s: %+v", w, r)
		}
	}
	if len(a.Runs) != 3*4 {
		t.Fatalf("every strategy and baseline must run in every window: %d runs", len(a.Runs))
	}
	if len(a.DatasetSHA256) != 64 || a.FillTiming != backtest.FillTiming {
		t.Fatalf("manifest fields missing: %q %q", a.DatasetSHA256, a.FillTiming)
	}
	c[5].Close += 0.01
	changed, _ := Evaluate(context.Background(), cfg(), c, strats)
	if changed.DatasetSHA256 == a.DatasetSHA256 {
		t.Fatal("dataset hash must change when data changes")
	}
}

// A strategy that loses on validation is not selected, however well it does
// on the held-out window; held-out results never drive selection.
func TestSelectionUsesValidationOnly(t *testing.T) {
	strats := map[string]backtest.StrategyRunner{"always_long": alwaysLong{}}

	down := series(100, append(append(repeat(0.1, 60), repeat(-0.5, 20)...), repeat(1.0, 20)...))
	r, err := Evaluate(context.Background(), cfg(), down, strats)
	if err != nil {
		t.Fatal(err)
	}
	if find(r, "always_long", HeldOut).ReturnPct <= 0 {
		t.Fatal("setup: strategy should look good on held-out")
	}
	if r.Selected != "" || !strings.Contains(r.SelectedReason, "no-trade") {
		t.Fatalf("selected %q (%s) despite losing on validation", r.Selected, r.SelectedReason)
	}

	up := series(100, append(append(repeat(0.1, 60), repeat(0.5, 20)...), repeat(-0.5, 20)...))
	r, _ = Evaluate(context.Background(), cfg(), up, strats)
	if r.Selected != "always_long" {
		t.Fatalf("expected selection by validation, got %q", r.Selected)
	}
	if find(r, "always_long", HeldOut).ReturnPct >= 0 {
		t.Fatal("the selected strategy's held-out loss must be reported, not hidden")
	}
}

func TestCostsAreCharged(t *testing.T) {
	flat := series(100, repeat(0, 100))
	r, err := Evaluate(context.Background(), cfg(), flat, nil)
	if err != nil {
		t.Fatal(err)
	}
	if got := find(r, BuyAndHold, Train).ReturnPct; got >= 0 {
		t.Fatalf("buy-and-hold on flat prices must lose its costs, got %.4f%%", got)
	}
}

func TestEvaluateRejectsBadInput(t *testing.T) {
	c := series(100, repeat(0.1, 100))
	bad := cfg()
	bad.Splits = [3]float64{0.5, 0.5, 0.5}
	if _, err := Evaluate(context.Background(), bad, c, nil); err == nil {
		t.Error("splits must sum to 1")
	}
	if _, err := Evaluate(context.Background(), cfg(), c[:20], nil); err == nil {
		t.Error("too few bars per window must fail")
	}
	shuffled := append([]adapter.Candle{}, c...)
	shuffled[10], shuffled[11] = shuffled[11], shuffled[10]
	if _, err := Evaluate(context.Background(), cfg(), shuffled, nil); err == nil {
		t.Error("out-of-order candles must fail")
	}
	r, err := Evaluate(context.Background(), cfg(), c, map[string]backtest.StrategyRunner{"missing": nil})
	if err != nil || find(r, "missing", Train).Error == "" {
		t.Fatalf("an unknown strategy is a recorded failed run, not a crash: %v", err)
	}
}
