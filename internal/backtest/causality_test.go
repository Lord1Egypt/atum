package backtest

import (
	"context"
	"testing"
	"time"

	"github.com/Lord1Egypt/atum/internal/adapter"
)

// thresholdStrategy buys when the last close exceeds a level and sells when it
// falls below another. It only looks at the window it is given.
type thresholdStrategy struct{ buyAbove, sellBelow float64 }

func (s thresholdStrategy) Evaluate(_ string, c []adapter.Candle) *BacktestSignal {
	last := c[len(c)-1].Close
	switch {
	case last > s.buyAbove:
		return &BacktestSignal{Action: ActionBuy}
	case last < s.sellBelow:
		return &BacktestSignal{Action: ActionSell}
	}
	return &BacktestSignal{Action: ActionHold}
}

func bar(i int, o, h, l, c float64) adapter.Candle {
	return adapter.Candle{Open: o, High: h, Low: l, Close: c, Volume: 1,
		Timestamp: time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC).Add(time.Duration(i) * time.Hour)}
}

func noCosts(size float64) BacktestConfig {
	return BacktestConfig{Symbol: "X", Capital: 10000, TradeSize: size}
}

// Regression for G0-10: a signal decided on bar i's close fills at bar i+1's
// open, never at the close it was computed from.
func TestEngineFillsAtNextBarOpen(t *testing.T) {
	candles := []adapter.Candle{
		bar(0, 100, 101, 99, 100),
		bar(1, 100, 121, 99, 120),  // buy signal on this close
		bar(2, 130, 131, 129, 130), // fill here at the open: 130
		bar(3, 130, 131, 79, 80),   // sell signal
		bar(4, 85, 86, 84, 85),     // exit at the open: 85
	}
	res, err := (&Engine{}).Run(context.Background(), noCosts(1), candles, thresholdStrategy{buyAbove: 110, sellBelow: 90})
	if err != nil {
		t.Fatal(err)
	}
	if res.TotalTrades != 1 {
		t.Fatalf("want 1 trade, got %d: %+v", res.TotalTrades, res.Trades)
	}
	tr := res.Trades[0]
	if tr.EntryPrice != 130 || !tr.OpenedAt.Equal(candles[2].Timestamp) {
		t.Fatalf("entry %v at %v, want 130 at bar 2", tr.EntryPrice, tr.OpenedAt)
	}
	if tr.ExitPrice != 85 || !tr.ClosedAt.Equal(candles[4].Timestamp) {
		t.Fatalf("exit %v at %v, want 85 at bar 4", tr.ExitPrice, tr.ClosedAt)
	}
	if res.FillTiming != FillTiming {
		t.Fatalf("fill timing not reported: %q", res.FillTiming)
	}
}

func TestEngineIgnoresSignalOnFinalBar(t *testing.T) {
	candles := []adapter.Candle{bar(0, 100, 101, 99, 100), bar(1, 100, 121, 99, 120)}
	res, err := (&Engine{}).Run(context.Background(), noCosts(1), candles, thresholdStrategy{buyAbove: 110, sellBelow: 0})
	if err != nil {
		t.Fatal(err)
	}
	if res.TotalTrades != 0 {
		t.Fatalf("a signal on the last bar has no bar to fill on, got %+v", res.Trades)
	}
}

// Prefix invariance: trades closed before bar n are identical whether or not
// later bars exist. A look-ahead would change them.
func TestEnginePrefixInvariance(t *testing.T) {
	candles := makeEngineCandles(120, 100, func(i int, prev float64) float64 {
		switch {
		case i%40 < 20:
			return prev + 1.5
		default:
			return prev - 1.5
		}
	})
	full, err := (&Engine{}).Run(context.Background(), noCosts(1), candles, &simpleTestStrategy{})
	if err != nil {
		t.Fatal(err)
	}
	for _, n := range []int{30, 60, 90} {
		prefix, err := (&Engine{}).Run(context.Background(), noCosts(1), candles[:n], &simpleTestStrategy{})
		if err != nil {
			t.Fatal(err)
		}
		cut := candles[n-1].Timestamp
		var a, b []TradeRecord
		for _, tr := range full.Trades {
			if tr.ClosedAt.Before(cut) {
				a = append(a, tr)
			}
		}
		for _, tr := range prefix.Trades {
			if tr.ClosedAt.Before(cut) {
				b = append(b, tr)
			}
		}
		if len(a) == 0 {
			t.Fatalf("n=%d: setup should produce closed trades", n)
		}
		if len(a) != len(b) {
			t.Fatalf("n=%d: %d vs %d trades", n, len(a), len(b))
		}
		for i := range a {
			if a[i] != b[i] {
				t.Fatalf("n=%d trade %d differs: %+v vs %+v", n, i, a[i], b[i])
			}
		}
	}
}

func openLong(sl, tp float64) *Portfolio {
	p := NewPortfolio(10000, 0, 0, 0)
	p.OpenPosition("X", SideLong, 1, 100, time.Time{})
	p.Positions[0].StopLoss, p.Positions[0].TakeProfit = sl, tp
	return p
}

func TestTickBarIntrabarStopsAndGaps(t *testing.T) {
	cases := []struct {
		name     string
		bar      adapter.Candle
		wantExit float64
		wantHit  bool
	}{
		{"low touches stop", bar(1, 100, 101, 89, 100), 90, true},
		{"high touches target", bar(1, 100, 111, 99, 100), 110, true},
		{"both in bar: stop first", bar(1, 100, 115, 85, 100), 90, true},
		{"gap below stop fills at open", bar(1, 80, 82, 78, 81), 80, true},
		{"gap above target fills at open", bar(1, 120, 125, 119, 121), 120, true},
		{"inside range", bar(1, 100, 105, 95, 100), 0, false},
	}
	for _, c := range cases {
		p := openLong(90, 110)
		closed := p.TickBar(c.bar)
		if c.wantHit != (len(closed) == 1) {
			t.Fatalf("%s: closed %+v", c.name, closed)
		}
		if c.wantHit && closed[0].ExitPrice != c.wantExit {
			t.Fatalf("%s: exit %v, want %v", c.name, closed[0].ExitPrice, c.wantExit)
		}
	}
}
