package backtest

import (
	"context"
	"errors"
	"math"
	"testing"
	"time"

	"github.com/Lord1Egypt/atum/internal/adapter"
)

// rangeAdapter serves a fixed history by open-time window, newest first like
// Bybit, and counts requests.
type rangeAdapter struct {
	mockCandleAdapter
	name     string
	history  []adapter.Candle
	requests int
}

func (r *rangeAdapter) Name() string { return r.name }

func (r *rangeAdapter) GetCandlesRange(_ context.Context, _, _ string, start, end time.Time, limit int) ([]adapter.Candle, error) {
	r.requests++
	var out []adapter.Candle
	for i := len(r.history) - 1; i >= 0 && len(out) < limit; i-- {
		c := r.history[i]
		if !c.Timestamp.Before(start) && !c.Timestamp.After(end) {
			out = append(out, c)
		}
	}
	return out, nil
}

func bars(base time.Time, n int, dur time.Duration) []adapter.Candle {
	out := make([]adapter.Candle, n)
	for i := range out {
		p := 100 + float64(i%17)
		out[i] = adapter.Candle{Open: p, High: p + 2, Low: p - 1, Close: p + 1, Volume: 10, Timestamp: base.Add(time.Duration(i) * dur)}
	}
	return out
}

var base = time.Date(2025, 3, 1, 0, 0, 0, 0, time.UTC)

// 1000 historical bars need five windowed requests; every bar is returned
// once, in order, and cached under the source venue (A09).
func TestMultiPageHistoricalLoad(t *testing.T) {
	db := setupTestDB(t)
	src := &rangeAdapter{name: "venue-a", history: bars(base, 1000, time.Minute)}
	dl := NewDataLoader(db, src)
	got, err := dl.LoadCandles(context.Background(), "BTC/USDT", "1m", base, base.Add(999*time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1000 || src.requests != 5 {
		t.Fatalf("got %d bars in %d requests", len(got), src.requests)
	}
	for i := 1; i < len(got); i++ {
		if got[i].Timestamp.Sub(got[i-1].Timestamp) != time.Minute {
			t.Fatalf("not contiguous at %d", i)
		}
	}
	// A second loader for another venue sees none of venue-a's cache.
	other := NewDataLoader(db, nil).WithSource("venue-b")
	if _, err := other.LoadCandles(context.Background(), "BTC/USDT", "1m", base, base.Add(999*time.Minute)); !errors.Is(err, ErrIncomplete) {
		t.Fatalf("venue-b must not read venue-a data: %v", err)
	}
	cached, err := NewDataLoader(db, nil).WithSource("venue-a").LoadCandles(context.Background(), "BTC/USDT", "1m", base, base.Add(999*time.Minute))
	if err != nil || len(cached) != 1000 {
		t.Fatalf("cache: %d %v", len(cached), err)
	}
}

// The previous loader requested the latest batch repeatedly; a past range
// was never reached. A latest-only adapter is now reported as incomplete.
func TestLatestOnlyAdapterCannotFakeHistory(t *testing.T) {
	recent := bars(time.Now().UTC().Truncate(time.Minute).Add(-300*time.Minute), 300, time.Minute)
	dl := NewDataLoader(setupTestDB(t), &mockCandleAdapter{candles: recent})
	if _, err := dl.LoadCandles(context.Background(), "BTC/USDT", "1m", base, base.Add(999*time.Minute)); !errors.Is(err, ErrIncomplete) {
		t.Fatalf("want ErrIncomplete, got %v", err)
	}
}

func TestGapsReportedNotHidden(t *testing.T) {
	h := bars(base, 100, time.Hour)
	h = append(h[:40], h[45:]...) // 5 missing hours
	dl := NewDataLoader(nil, &rangeAdapter{name: "v", history: h})
	ds, err := dl.LoadDataset(context.Background(), "BTC/USDT", "1h", base, base.Add(99*time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if ds.Complete() || len(ds.Gaps) != 1 || !ds.Gaps[0].From.Equal(base.Add(40*time.Hour)) || !ds.Gaps[0].To.Equal(base.Add(44*time.Hour)) {
		t.Fatalf("gaps %+v", ds.Gaps)
	}
	if _, err := dl.LoadCandles(context.Background(), "BTC/USDT", "1h", base, base.Add(99*time.Hour)); !errors.Is(err, ErrIncomplete) {
		t.Fatalf("gapped data must not load as complete: %v", err)
	}
}

func TestDuplicatesDedupedConflictsRejected(t *testing.T) {
	h := bars(base, 10, time.Hour)
	dup := append(append([]adapter.Candle{}, h...), h[3], h[7])
	ds, err := NewDataLoader(nil, &rangeAdapter{name: "v", history: dup}).LoadDataset(context.Background(), "X", "1h", base, base.Add(9*time.Hour))
	if err != nil || len(ds.Candles) != 10 || !ds.Complete() {
		t.Fatalf("dedupe: %d %v", len(ds.Candles), err)
	}
	bad := h[3]
	bad.Close = bad.Close + 0.5
	conflict := append(append([]adapter.Candle{}, h...), bad)
	if _, err := NewDataLoader(nil, &rangeAdapter{name: "v", history: conflict}).LoadDataset(context.Background(), "X", "1h", base, base.Add(9*time.Hour)); !errors.Is(err, ErrInvalidCandle) {
		t.Fatalf("conflicting duplicate: %v", err)
	}
}

func TestInvalidOHLCVRejected(t *testing.T) {
	for name, mut := range map[string]func(*adapter.Candle){
		"nan":        func(c *adapter.Candle) { c.Close = math.NaN() },
		"zero price": func(c *adapter.Candle) { c.Low = 0 },
		"neg volume": func(c *adapter.Candle) { c.Volume = -1 },
		"high<close": func(c *adapter.Candle) { c.High = c.Close - 1 },
	} {
		h := bars(base, 5, time.Hour)
		mut(&h[2])
		if _, err := NewDataLoader(nil, &rangeAdapter{name: "v", history: h}).LoadDataset(context.Background(), "X", "1h", base, base.Add(4*time.Hour)); !errors.Is(err, ErrInvalidCandle) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// The still-open bar is excluded and not cached.
func TestUnclosedBarExcluded(t *testing.T) {
	now := base.Add(10*time.Hour + 30*time.Minute)
	db := setupTestDB(t)
	dl := NewDataLoader(db, &rangeAdapter{name: "v", history: bars(base, 11, time.Hour)})
	dl.now = func() time.Time { return now }
	got, err := dl.LoadCandles(context.Background(), "X", "1h", base, now)
	if err != nil || len(got) != 10 || !got[9].Timestamp.Equal(base.Add(9*time.Hour)) {
		t.Fatalf("got %d bars, err %v", len(got), err)
	}
	var n int
	db.QueryRow(`SELECT COUNT(*) FROM candle_cache_v2`).Scan(&n)
	if n != 10 {
		t.Fatalf("cached %d bars, want 10 closed", n)
	}
}

// The dataset hash identifies the exact series.
func TestDatasetHashStable(t *testing.T) {
	h := bars(base, 20, time.Hour)
	a, _ := NewDataLoader(nil, &rangeAdapter{name: "v", history: h}).LoadDataset(context.Background(), "X", "1h", base, base.Add(19*time.Hour))
	b, _ := NewDataLoader(nil, &rangeAdapter{name: "v", history: h}).LoadDataset(context.Background(), "X", "1h", base, base.Add(19*time.Hour))
	h[5].Close += 0.25
	c, _ := NewDataLoader(nil, &rangeAdapter{name: "v", history: h}).LoadDataset(context.Background(), "X", "1h", base, base.Add(19*time.Hour))
	if a.SHA256 == "" || a.SHA256 != b.SHA256 || a.SHA256 == c.SHA256 {
		t.Fatalf("hashes %s %s %s", a.SHA256, b.SHA256, c.SHA256)
	}
}
