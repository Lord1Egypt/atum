package backtest

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/Lord1Egypt/atum/internal/adapter"
)

const (
	maxCandlesPerRequest = 200
	// MaxDatasetCandles bounds one load (memory and request count).
	MaxDatasetCandles = 200_000
)

var (
	// ErrIncomplete means the dataset does not cover the requested range
	// (gaps, truncation or no historical source). Results built on it must
	// not be reported as full-period results.
	ErrIncomplete = errors.New("historical data incomplete")
	// ErrInvalidCandle means the source returned an impossible OHLCV bar.
	ErrInvalidCandle = errors.New("invalid candle")
)

// RangeCandles is implemented by adapters that serve historical candles by
// open-time range. Without it only the latest candles are reachable.
type RangeCandles interface {
	// GetCandlesRange returns up to limit candles whose open time is in
	// [start, end], oldest first.
	GetCandlesRange(ctx context.Context, symbol, timeframe string, start, end time.Time, limit int) ([]adapter.Candle, error)
}

// Gap is a missing interval of candle open times [From, To].
type Gap struct {
	From time.Time `json:"from"`
	To   time.Time `json:"to"`
}

// Dataset is a validated candle series with its provenance. Candle
// Timestamp is the bar's open time; only closed bars are included.
type Dataset struct {
	Source    string           `json:"source"`
	Symbol    string           `json:"symbol"`
	Timeframe string           `json:"timeframe"`
	From      time.Time        `json:"from"`
	To        time.Time        `json:"to"`
	Candles   []adapter.Candle `json:"-"`
	Gaps      []Gap            `json:"gaps,omitempty"`
	// SHA256 identifies the exact series (open time and OHLCV values).
	SHA256 string `json:"sha256"`
}

// Complete reports whether every expected bar in [From, To] is present.
func (d Dataset) Complete() bool { return len(d.Gaps) == 0 && len(d.Candles) > 0 }

// DataLoader fetches historical candles from an exchange adapter and caches
// them in SQLite, keyed by source venue, symbol, timeframe and open time. If
// the adapter is nil it operates in cache-only mode.
type DataLoader struct {
	db      *sql.DB
	adapter adapter.TradingAdapter
	now     func() time.Time
	// cacheSource is the venue read in cache-only mode.
	cacheSource string
}

// NewDataLoader creates a DataLoader. adp may be nil for cache-only mode.
func NewDataLoader(db *sql.DB, adp adapter.TradingAdapter) *DataLoader {
	return &DataLoader{db: db, adapter: adp, now: time.Now}
}

// WithSource names the cached venue to read in cache-only mode.
func (d *DataLoader) WithSource(name string) *DataLoader {
	d.cacheSource = name
	return d
}

func (d *DataLoader) source() string {
	if d.adapter == nil {
		return d.cacheSource
	}
	return d.adapter.Name()
}

// LoadCandles returns closed candles for [from, to] and fails with
// ErrIncomplete unless the whole range is covered.
func (d *DataLoader) LoadCandles(ctx context.Context, symbol, timeframe string, from, to time.Time) ([]adapter.Candle, error) {
	ds, err := d.LoadDataset(ctx, symbol, timeframe, from, to)
	if err != nil {
		return nil, err
	}
	if !ds.Complete() {
		return nil, fmt.Errorf("%w: %s %s %s from %s to %s: %d bars, %d gaps", ErrIncomplete, ds.Source, symbol, timeframe,
			ds.From.Format(time.RFC3339), ds.To.Format(time.RFC3339), len(ds.Candles), len(ds.Gaps))
	}
	return ds.Candles, nil
}

// LoadDataset returns the validated candles available for [from, to] and
// reports any gaps instead of hiding them. The range end is clipped to the
// last closed bar.
func (d *DataLoader) LoadDataset(ctx context.Context, symbol, timeframe string, from, to time.Time) (Dataset, error) {
	dur := timeframeToDuration(timeframe)
	if dur == 0 {
		return Dataset{}, fmt.Errorf("unsupported timeframe %q", timeframe)
	}
	from, to = from.UTC(), to.UTC()
	if lastClosed := d.now().UTC().Add(-dur); to.After(lastClosed) {
		to = lastClosed
	}
	if to.Before(from) {
		return Dataset{}, fmt.Errorf("%w: empty range", ErrIncomplete)
	}
	if expected := to.Sub(from)/dur + 1; expected > MaxDatasetCandles {
		return Dataset{}, fmt.Errorf("range needs %d candles, above the %d limit", expected, MaxDatasetCandles)
	}
	ds := Dataset{Source: d.source(), Symbol: symbol, Timeframe: timeframe, From: from, To: to}

	cached, err := d.loadFromCache(ctx, ds.Source, symbol, timeframe, from, to)
	if err != nil {
		return Dataset{}, fmt.Errorf("cache read: %w", err)
	}
	candles := cached
	if gaps(cached, from, to, dur) != nil && d.adapter != nil {
		fetched, err := d.fetchFromExchange(ctx, symbol, timeframe, from, to, dur)
		if err != nil {
			return Dataset{}, fmt.Errorf("exchange fetch: %w", err)
		}
		if err := d.writeToCache(ctx, ds.Source, symbol, timeframe, fetched); err != nil {
			return Dataset{}, fmt.Errorf("cache write: %w", err)
		}
		candles = append(candles, fetched...)
	}
	if candles, err = normalize(candles, from, to, d.now().UTC(), dur); err != nil {
		return Dataset{}, err
	}
	ds.Candles = candles
	ds.Gaps = gaps(candles, from, to, dur)
	ds.SHA256 = hashCandles(candles)
	return ds, nil
}

// fetchFromExchange pages forward by open-time windows. Adapters without range
// support can only serve the latest candles; one request is made and the
// result is checked for coverage like any other.
func (d *DataLoader) fetchFromExchange(ctx context.Context, symbol, timeframe string, from, to time.Time, dur time.Duration) ([]adapter.Candle, error) {
	rc, ok := d.adapter.(RangeCandles)
	if !ok {
		n := int(d.now().Sub(from)/dur) + 1
		if n > maxCandlesPerRequest {
			n = maxCandlesPerRequest
		}
		return d.adapter.GetCandles(ctx, symbol, timeframe, n)
	}
	// Each request covers a window of at most one page of bars, so sources
	// that return the newest bars of a window (Bybit) cannot skip any. An
	// empty window is a gap in the source, reported later, not the end.
	var all []adapter.Candle
	for cursor := from; !cursor.After(to); {
		end := cursor.Add(time.Duration(maxCandlesPerRequest-1) * dur)
		if end.After(to) {
			end = to
		}
		batch, err := rc.GetCandlesRange(ctx, symbol, timeframe, cursor, end, maxCandlesPerRequest)
		if err != nil {
			return nil, err
		}
		all = append(all, batch...)
		if len(all) > MaxDatasetCandles {
			return nil, fmt.Errorf("source returned more than %d candles", MaxDatasetCandles)
		}
		cursor = end.Add(dur)
	}
	return all, nil
}

// normalize validates, deduplicates and sorts candles, keeping closed bars
// whose open time is in [from, to]. Conflicting duplicates are an error.
func normalize(in []adapter.Candle, from, to, now time.Time, dur time.Duration) ([]adapter.Candle, error) {
	byTime := make(map[int64]adapter.Candle, len(in))
	for _, c := range in {
		c.Timestamp = c.Timestamp.UTC()
		if c.Timestamp.Before(from) || c.Timestamp.After(to) || c.Timestamp.Add(dur).After(now) {
			continue
		}
		if err := validCandle(c); err != nil {
			return nil, fmt.Errorf("%w at %s: %v", ErrInvalidCandle, c.Timestamp.Format(time.RFC3339), err)
		}
		k := c.Timestamp.Unix()
		if prev, ok := byTime[k]; ok && prev != c {
			return nil, fmt.Errorf("%w: conflicting duplicate bars at %s", ErrInvalidCandle, c.Timestamp.Format(time.RFC3339))
		}
		byTime[k] = c
	}
	out := make([]adapter.Candle, 0, len(byTime))
	for _, c := range byTime {
		out = append(out, c)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Timestamp.Before(out[j].Timestamp) })
	return out, nil
}

func validCandle(c adapter.Candle) error {
	for _, v := range []float64{c.Open, c.High, c.Low, c.Close, c.Volume} {
		if math.IsNaN(v) || math.IsInf(v, 0) {
			return fmt.Errorf("non-finite value")
		}
	}
	switch {
	case c.Open <= 0 || c.High <= 0 || c.Low <= 0 || c.Close <= 0:
		return fmt.Errorf("non-positive price")
	case c.Volume < 0:
		return fmt.Errorf("negative volume")
	case c.Low > math.Min(c.Open, c.Close) || c.High < math.Max(c.Open, c.Close):
		return fmt.Errorf("open/close outside low-high")
	}
	return nil
}

// gaps lists missing bars in [from, to] for sorted candles; nil if none.
func gaps(c []adapter.Candle, from, to time.Time, dur time.Duration) []Gap {
	var out []Gap
	next := from
	for _, x := range c {
		if x.Timestamp.Sub(next) >= dur {
			out = append(out, Gap{From: next, To: x.Timestamp.Add(-dur)})
		}
		if x.Timestamp.Add(dur).After(next) {
			next = x.Timestamp.Add(dur)
		}
	}
	if !next.After(to) {
		out = append(out, Gap{From: next, To: to})
	}
	return out
}

func hashCandles(c []adapter.Candle) string {
	h := sha256.New()
	var buf [8]byte
	for _, x := range c {
		binary.BigEndian.PutUint64(buf[:], uint64(x.Timestamp.Unix()))
		h.Write(buf[:])
		for _, v := range []float64{x.Open, x.High, x.Low, x.Close, x.Volume} {
			binary.BigEndian.PutUint64(buf[:], math.Float64bits(v))
			h.Write(buf[:])
		}
	}
	return hex.EncodeToString(h.Sum(nil))
}

func (d *DataLoader) loadFromCache(ctx context.Context, source, symbol, timeframe string, from, to time.Time) ([]adapter.Candle, error) {
	if d.db == nil {
		return nil, nil // no cache configured
	}
	rows, err := d.db.QueryContext(ctx,
		`SELECT timestamp, open, high, low, close, volume
		 FROM candle_cache_v2
		 WHERE source = ? AND symbol = ? AND timeframe = ? AND timestamp >= ? AND timestamp <= ?
		 ORDER BY timestamp ASC`,
		source, symbol, timeframe, from.Unix(), to.Unix(),
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var candles []adapter.Candle
	for rows.Next() {
		var ts int64
		var c adapter.Candle
		if err := rows.Scan(&ts, &c.Open, &c.High, &c.Low, &c.Close, &c.Volume); err != nil {
			return nil, err
		}
		c.Timestamp = time.Unix(ts, 0).UTC()
		candles = append(candles, c)
	}
	return candles, rows.Err()
}

func (d *DataLoader) writeToCache(ctx context.Context, source, symbol, timeframe string, candles []adapter.Candle) error {
	if d.db == nil || len(candles) == 0 {
		return nil
	}
	now := d.now().UTC()
	dur := timeframeToDuration(timeframe)
	tx, err := d.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()

	stmt, err := tx.PrepareContext(ctx,
		`INSERT OR REPLACE INTO candle_cache_v2 (source, symbol, timeframe, timestamp, open, high, low, close, volume)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`)
	if err != nil {
		return err
	}
	defer stmt.Close()

	for _, c := range candles {
		// Only closed, valid bars are cached; an open bar would freeze a
		// partial value.
		if c.Timestamp.Add(dur).After(now) || validCandle(c) != nil {
			continue
		}
		if _, err := stmt.ExecContext(ctx, source, symbol, timeframe, c.Timestamp.Unix(), c.Open, c.High, c.Low, c.Close, c.Volume); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// timeframeToDuration converts timeframe strings like "1m", "5m", "1h", "4h",
// "1d", "1w" to their corresponding time.Duration.
func timeframeToDuration(tf string) time.Duration {
	if len(tf) < 2 {
		return 0
	}

	unit := tf[len(tf)-1]
	numStr := strings.TrimRight(tf[:len(tf)-1], " ")
	num, err := strconv.Atoi(numStr)
	if err != nil || num <= 0 {
		return 0
	}

	switch unit {
	case 'm':
		return time.Duration(num) * time.Minute
	case 'h':
		return time.Duration(num) * time.Hour
	case 'd':
		return time.Duration(num) * 24 * time.Hour
	case 'w':
		return time.Duration(num) * 168 * time.Hour
	default:
		return 0
	}
}
