package ledger

import (
	"context"
	"fmt"
	"hash/fnv"
	"math"
	"math/rand/v2"
	"sync"
	"time"

	"github.com/Lord1Egypt/atum/internal/adapter"
)

// SyntheticQuotes is a deterministic offline QuoteSource for demos and
// fixtures. Each symbol follows a seeded geometric random walk that advances
// one step per Interval; a quote's timestamp is the tick it was generated at.
// The values are synthetic, not market observations.
type SyntheticQuotes struct {
	Seed      uint64
	Interval  time.Duration
	SpreadBps float64 // full bid/ask spread in basis points of the mid
	Vol       float64 // per-step log-return standard deviation

	mu     sync.Mutex
	start  time.Time
	now    func() time.Time
	series map[string]*walk
}

type walk struct {
	rng  *rand.Rand
	mid  float64
	step int64
}

// NewSyntheticQuotes creates walks for the given symbols and start prices,
// anchored at the current time.
func NewSyntheticQuotes(seed uint64, interval time.Duration, spreadBps, vol float64, start map[string]float64) (*SyntheticQuotes, error) {
	if interval <= 0 || spreadBps < 0 || vol < 0 || len(start) == 0 {
		return nil, fmt.Errorf("synthetic quotes: positive interval, non-negative spread and volatility, and at least one symbol are required")
	}
	q := &SyntheticQuotes{Seed: seed, Interval: interval, SpreadBps: spreadBps, Vol: vol,
		now: time.Now, series: map[string]*walk{}}
	q.start = q.now().Truncate(interval)
	for sym, p := range start {
		if !(p > 0) || math.IsInf(p, 0) {
			return nil, fmt.Errorf("synthetic quotes: invalid start price for %s", sym)
		}
		h := fnv.New64a()
		h.Write([]byte(sym))
		q.series[sym] = &walk{rng: rand.New(rand.NewPCG(seed, h.Sum64())), mid: p}
	}
	return q, nil
}

// Symbols lists the symbols the source can quote.
func (q *SyntheticQuotes) Symbols() []string {
	q.mu.Lock()
	defer q.mu.Unlock()
	out := make([]string, 0, len(q.series))
	for s := range q.series {
		out = append(out, s)
	}
	return out
}

func (q *SyntheticQuotes) GetPrice(_ context.Context, symbol string) (*adapter.Price, error) {
	q.mu.Lock()
	defer q.mu.Unlock()
	w, ok := q.series[symbol]
	if !ok {
		return nil, fmt.Errorf("synthetic quotes: no series for %s", symbol)
	}
	target := int64(q.now().Sub(q.start) / q.Interval)
	for w.step < target {
		w.mid *= math.Exp(q.Vol * w.rng.NormFloat64())
		w.step++
	}
	half := w.mid * q.SpreadBps / 20000
	return &adapter.Price{
		Symbol: symbol, Bid: w.mid - half, Ask: w.mid + half, Last: w.mid,
		Timestamp:  q.start.Add(time.Duration(w.step) * q.Interval),
		Provenance: adapter.ProvenanceSynthetic, Source: "atum-synthetic",
	}, nil
}
