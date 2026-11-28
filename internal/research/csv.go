package research

import (
	"encoding/csv"
	"errors"
	"fmt"
	"io"
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/Lord1Egypt/atum/internal/adapter"
)

// MaxCSVRows bounds an imported candle file.
const MaxCSVRows = 2_000_000

// LoadCandlesCSV reads candles with columns timestamp,open,high,low,close
// and an optional volume. Timestamps are RFC 3339 or Unix milliseconds; an
// optional header row is skipped. Rows must be strictly increasing in time
// and internally consistent (low <= open, close <= high; positive prices).
// Bad rows are errors, never silently dropped.
func LoadCandlesCSV(r io.Reader) ([]adapter.Candle, error) {
	cr := csv.NewReader(r)
	cr.FieldsPerRecord = -1
	cr.ReuseRecord = true
	var out []adapter.Candle
	for line := 1; ; line++ {
		rec, err := cr.Read()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("csv line %d: %w", line, err)
		}
		if line == 1 && len(rec) > 0 && strings.EqualFold(strings.TrimSpace(rec[0]), "timestamp") {
			continue
		}
		if len(rec) < 5 || len(rec) > 6 {
			return nil, fmt.Errorf("csv line %d: want 5 or 6 columns, got %d", line, len(rec))
		}
		ts, err := parseTime(strings.TrimSpace(rec[0]))
		if err != nil {
			return nil, fmt.Errorf("csv line %d: %w", line, err)
		}
		var v [5]float64
		for i := 1; i < len(rec); i++ {
			f, err := strconv.ParseFloat(strings.TrimSpace(rec[i]), 64)
			if err != nil || math.IsNaN(f) || math.IsInf(f, 0) {
				return nil, fmt.Errorf("csv line %d: column %d is not a finite number", line, i+1)
			}
			v[i-1] = f
		}
		c := adapter.Candle{Timestamp: ts, Open: v[0], High: v[1], Low: v[2], Close: v[3], Volume: v[4]}
		if c.Open <= 0 || c.Close <= 0 || c.Low <= 0 || c.Low > math.Min(c.Open, c.Close) || c.High < math.Max(c.Open, c.Close) || c.Volume < 0 {
			return nil, fmt.Errorf("csv line %d: inconsistent OHLCV", line)
		}
		if n := len(out); n > 0 && !ts.After(out[n-1].Timestamp) {
			return nil, fmt.Errorf("csv line %d: timestamp not after the previous row", line)
		}
		if len(out) >= MaxCSVRows {
			return nil, fmt.Errorf("csv: more than %d rows", MaxCSVRows)
		}
		out = append(out, c)
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("csv: no candles")
	}
	return out, nil
}

func parseTime(s string) (time.Time, error) {
	if t, err := time.Parse(time.RFC3339, s); err == nil {
		return t.UTC(), nil
	}
	ms, err := strconv.ParseInt(s, 10, 64)
	if err != nil || ms <= 0 {
		return time.Time{}, fmt.Errorf("timestamp %q is neither RFC 3339 nor Unix milliseconds", s)
	}
	return time.UnixMilli(ms).UTC(), nil
}
