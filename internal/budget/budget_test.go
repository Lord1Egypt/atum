package budget_test

import (
	"context"
	"errors"
	"math"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/Lord1Egypt/atum/internal/budget"
	"github.com/Lord1Egypt/atum/internal/database"
)

func daily(t *testing.T, path, holder string, tokens int64, usd float64) *budget.DailyMeter {
	t.Helper()
	db, err := database.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	m, err := budget.NewDailyMeter(db, holder, tokens, usd)
	if err != nil {
		t.Fatal(err)
	}
	return m
}

var bound = budget.Bound{InputTokens: 60, OutputTokens: 40}

// Concurrent reservations never exceed the cap (R03).
func TestDailyConcurrentReservationsNeverExceed(t *testing.T) {
	m := daily(t, filepath.Join(t.TempDir(), "b.db"), "global", 1000, 0)
	var ok atomic.Int32
	var wg sync.WaitGroup
	for i := 0; i < 50; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if tk, err := m.Reserve(context.Background(), bound); err == nil {
				ok.Add(1)
				tk.Settle(budget.Completed, budget.Usage{Known: true, InputTokens: 60, OutputTokens: 40})
			}
		}()
	}
	wg.Wait()
	used, reserved, _, _ := m.Used(context.Background())
	if ok.Load() != 10 || used != 1000 || reserved != 0 {
		t.Fatalf("admitted %d used %d reserved %d", ok.Load(), used, reserved)
	}
}

// The USD cap refuses unpriced requests and bounds priced ones.
func TestDailyUSDCap(t *testing.T) {
	m := daily(t, filepath.Join(t.TempDir(), "b.db"), "global", 1_000_000, 0.25)
	if _, err := m.Reserve(context.Background(), bound); !errors.Is(err, budget.ErrUndeterminable) {
		t.Fatalf("unpriced request under a USD cap: %v", err)
	}
	if _, err := m.Priced(budget.Prices{Input: math.NaN()}, true).Reserve(context.Background(), bound); err == nil {
		t.Fatal("NaN price accepted")
	}
	p := m.Priced(budget.Prices{Input: 0.001, Output: 0.001}, true) // $0.10 per request bound
	n := 0
	for {
		tk, err := p.Reserve(context.Background(), bound)
		if err != nil {
			if !errors.Is(err, budget.ErrExhausted) {
				t.Fatal(err)
			}
			break
		}
		tk.Settle(budget.Completed, budget.Usage{Known: true, InputTokens: 60, OutputTokens: 40})
		n++
	}
	cost, _ := m.UsedCost(context.Background())
	if n != 2 || cost > 0.25 || math.Abs(cost-0.2) > 1e-9 {
		t.Fatalf("requests %d cost %v", n, cost)
	}
}

// All admits only if every meter admits, and releases earlier reservations
// when a later meter refuses.
func TestAllReleasesOnRefusal(t *testing.T) {
	dir := t.TempDir()
	a := daily(t, filepath.Join(dir, "a.db"), "experiment", 1000, 0)
	b := daily(t, filepath.Join(dir, "b.db"), "global", 150, 0)
	all := budget.All(a, b)
	tk, err := all.Reserve(context.Background(), bound)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := all.Reserve(context.Background(), bound); !errors.Is(err, budget.ErrExhausted) {
		t.Fatalf("global cap must refuse: %v", err)
	}
	if _, reserved, _, _ := a.Used(context.Background()); reserved != 100 {
		t.Fatalf("refused reservation not released from the first meter: %d", reserved)
	}
	tk.Settle(budget.Failed, budget.Usage{})
	ua, _, _, _ := a.Used(context.Background())
	ub, _, _, _ := b.Used(context.Background())
	if ua != 100 || ub != 100 {
		t.Fatalf("failed request must be charged to both: %d %d", ua, ub)
	}
	if _, err := budget.All().Reserve(context.Background(), bound); !errors.Is(err, budget.ErrUndeterminable) {
		t.Fatalf("no meter must refuse: %v", err)
	}
}

// Reservations outstanding at a crash are charged in full on restart; a
// settled reservation is not charged again; usage above the bound blocks.
func TestDailyRecoveryAndAboveBound(t *testing.T) {
	path := filepath.Join(t.TempDir(), "b.db")
	m := daily(t, path, "global", 10_000, 0)
	settled, _ := m.Reserve(context.Background(), bound)
	settled.Settle(budget.Completed, budget.Usage{Known: true, InputTokens: 10, OutputTokens: 5})
	if _, err := m.Reserve(context.Background(), bound); err != nil { // left outstanding
		t.Fatal(err)
	}
	m2 := daily(t, path, "global", 10_000, 0)
	used, reserved, _, _ := m2.Used(context.Background())
	if used != 115 || reserved != 0 {
		t.Fatalf("recovery: used %d reserved %d", used, reserved)
	}
	tk, _ := m2.Reserve(context.Background(), bound)
	tk.Settle(budget.Completed, budget.Usage{Known: true, InputTokens: 500, OutputTokens: 1})
	if _, err := m2.Reserve(context.Background(), bound); !errors.Is(err, budget.ErrUndeterminable) {
		t.Fatalf("usage above the bound must block: %v", err)
	}
	if tk.Settle(budget.Completed, budget.Usage{Known: true}) == nil {
		t.Fatal("second settlement accepted")
	}
}
