package experiment

import (
	"context"
	"errors"
	"math"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Lord1Egypt/atum/internal/budget"
	"github.com/Lord1Egypt/atum/internal/database"
)

// ─── 1. Hard budget enforcement ─────────────────────────────────────────

// Every request reserves its upper bound first; the request that would not
// fit is never sent, so tokens never exceed the cap, even mid-cycle across
// tool iterations.
func TestTokenBudgetNeverOvershoots(t *testing.T) {
	// Each request: bound 300+200 = 500, actual 200+200 = 400. Cap 2000:
	// 1st reserve 0+500 ok -> used 400; 2nd 900 ok -> 800; 3rd 1300 -> 1200;
	// 4th 1700 -> 1600; 5th 2100 > 2000 -> refused, not sent.
	r := &fakeRunner{callsPerRun: 3, usage: &budget.Usage{Known: true, InputTokens: 200, OutputTokens: 200}}
	m := newManager(t, r, "")
	sp := spec(100)
	sp.MaxTokens = 2000
	e, err := m.Create(sp)
	if err != nil {
		t.Fatal(err)
	}
	m.Start(e.ID)
	done := waitStatus(t, m, e.ID, Completed)
	if r.requests.Load() != 4 || done.TokensUsed != 1600 || done.TokensReserved != 0 {
		t.Fatalf("requests %d used %d reserved %d", r.requests.Load(), done.TokensUsed, done.TokensReserved)
	}
	if done.TokensUsed > int64(sp.MaxTokens) || !strings.Contains(done.Reason, "budget would be exceeded") {
		t.Fatalf("overshoot or wrong reason: %+v", done)
	}
}

func TestCostCapReservesUpperBoundBeforeEachRequest(t *testing.T) {
	// $1 per 1000 tokens both ways: bound cost $0.50, actual $0.40; cap $1.00.
	// 1st: 0+0.5 ok -> 0.40; 2nd: 0.9 ok -> 0.80; 3rd: 1.3 > 1.0 refused.
	r := &fakeRunner{callsPerRun: 5, usage: &budget.Usage{Known: true, InputTokens: 200, OutputTokens: 200}}
	m := newManager(t, r, "")
	m.SetPricing(func() (float64, float64, bool) { return 0.001, 0.001, true })
	sp := spec(100)
	sp.MaxCostUSD = 1.0
	sp.MaxTokens = 1_000_000
	e, err := m.Create(sp)
	if err != nil {
		t.Fatal(err)
	}
	m.Start(e.ID)
	done := waitStatus(t, m, e.ID, Completed)
	if r.requests.Load() != 2 || math.Abs(done.CostUSD-0.8) > 1e-9 || done.CostUSD > sp.MaxCostUSD {
		t.Fatalf("requests %d cost %.6f", r.requests.Load(), done.CostUSD)
	}
}

func TestInvalidPricingRejected(t *testing.T) {
	m := newManager(t, &fakeRunner{}, "")
	sp := spec(1)
	sp.MaxCostUSD = 1
	for name, f := range map[string]PricingFunc{
		"unknown":  func() (float64, float64, bool) { return 0, 0, false },
		"negative": func() (float64, float64, bool) { return -1, 0, true },
		"nan":      func() (float64, float64, bool) { return math.NaN(), 0, true },
		"inf":      func() (float64, float64, bool) { return 0, math.Inf(1), true },
	} {
		m.SetPricing(f)
		if _, err := m.Create(sp); !errors.Is(err, ErrInvalid) {
			t.Errorf("%s pricing accepted: %v", name, err)
		}
	}
	sp.MaxCostUSD = math.NaN()
	m.SetPricing(func() (float64, float64, bool) { return 0, 0, true })
	if _, err := m.Create(sp); !errors.Is(err, ErrInvalid) {
		t.Errorf("NaN cap accepted: %v", err)
	}
}

func TestFailedRequestChargesFullReservation(t *testing.T) {
	r := &fakeRunner{outcome: budget.Failed}
	m := newManager(t, r, "")
	e, _ := m.Create(spec(1))
	m.Start(e.ID)
	done := waitStatus(t, m, e.ID, Completed)
	if done.TokensUsed != 500 || done.TokensReserved != 0 {
		t.Fatalf("a failed request must charge its 500-token bound: used %d reserved %d", done.TokensUsed, done.TokensReserved)
	}
}

// ─── 3. Usage accounting ────────────────────────────────────────────────

// Missing usage is not zero usage: the reservation is charged, further
// requests are blocked and the experiment pauses; resuming clears the block.
func TestMissingUsageChargesReservationAndPauses(t *testing.T) {
	r := &fakeRunner{callsPerRun: 3, usage: &budget.Usage{Known: false}}
	m := newManager(t, r, "")
	e, _ := m.Create(spec(100))
	m.Start(e.ID)
	p := waitStatus(t, m, e.ID, Paused)
	if r.requests.Load() != 1 || p.TokensUsed != 500 || !p.UsageUnknown || !strings.Contains(p.Reason, "could not be determined") {
		t.Fatalf("requests %d used %d unknown %v reason %q", r.requests.Load(), p.TokensUsed, p.UsageUnknown, p.Reason)
	}
	r.usage = &budget.Usage{Known: true, InputTokens: 0, OutputTokens: 0} // valid zero usage
	if _, err := m.Start(e.ID); err != nil {
		t.Fatal(err)
	}
	waitStatus(t, m, e.ID, Running)
	m.Stop(e.ID)
	if got, _ := m.Get(e.ID); got.UsageUnknown {
		t.Fatal("explicit resume acknowledges the earlier unknown usage")
	}
}

func TestUsageAboveBoundBlocksFurtherRequests(t *testing.T) {
	r := &fakeRunner{callsPerRun: 3, usage: &budget.Usage{Known: true, InputTokens: 10_000, OutputTokens: 1}}
	m := newManager(t, r, "")
	e, _ := m.Create(spec(100))
	m.Start(e.ID)
	p := waitStatus(t, m, e.ID, Paused)
	if r.requests.Load() != 1 || !p.UsageUnknown {
		t.Fatalf("requests %d unknown %v", r.requests.Load(), p.UsageUnknown)
	}
}

// ─── 4. Lifecycle generations ───────────────────────────────────────────

// A worker that ignores cancellation must not overlap a resumed run, and its
// late result must not modify the newer generation's state.
func TestNoOverlapAfterPauseResume(t *testing.T) {
	block := make(chan struct{})
	r := &fakeRunner{block: block, ignoreCtx: true}
	m := newManager(t, r, "")
	m.joinTimeout = 100 * time.Millisecond
	e, _ := m.Create(spec(100))
	m.Start(e.ID)
	for r.calls.Load() == 0 {
		time.Sleep(time.Millisecond)
	}
	paused, err := m.Pause(e.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := m.Start(e.ID); !errors.Is(err, ErrTransition) {
		t.Fatalf("resume while the old worker runs must wait and then refuse: %v", err)
	}
	if r.calls.Load() != 1 {
		t.Fatal("a second worker started while the first was still running")
	}
	close(block) // the stale worker finishes late
	time.Sleep(50 * time.Millisecond)
	after, _ := m.Get(e.ID)
	if after.Cycles != 0 || after.Status != Paused || after.Generation != paused.Generation {
		t.Fatalf("stale worker modified state: %+v", after)
	}
	// block is closed now, so later runs pass straight through.
	if _, err := m.Start(e.ID); err != nil {
		t.Fatalf("resume after the old worker exited: %v", err)
	}
	for r.calls.Load() < 3 {
		time.Sleep(time.Millisecond)
	}
	m.Stop(e.ID)
	if r.maxActive.Load() != 1 {
		t.Fatalf("runs overlapped: max concurrent %d", r.maxActive.Load())
	}
}

// ─── 5. Durable accounting ──────────────────────────────────────────────

// A failing event write (simulated disk/database failure) stops the run:
// no further provider requests, status failed with the cause.
func TestCycleCommitFailureFailsClosed(t *testing.T) {
	r := &fakeRunner{}
	m := newManager(t, r, "")
	e, _ := m.Create(spec(100))
	if _, err := m.db.Exec(`CREATE TRIGGER fail_cycle BEFORE INSERT ON experiment_events WHEN NEW.kind = 'cycle'
		BEGIN SELECT RAISE(ABORT, 'simulated disk failure'); END`); err != nil {
		t.Fatal(err)
	}
	m.Start(e.ID)
	f := waitStatus(t, m, e.ID, Failed)
	time.Sleep(30 * time.Millisecond)
	if r.calls.Load() != 1 || !strings.Contains(f.Reason, "persistence failure") || f.Cycles != 0 {
		t.Fatalf("calls %d cycles %d reason %q", r.calls.Load(), f.Cycles, f.Reason)
	}
	if f.TokensUsed != 150 {
		t.Fatalf("the provider call's usage must still be recorded: %d", f.TokensUsed)
	}
}

// A failing usage write blocks the next request in the same cycle.
func TestUsageWriteFailureStopsRequests(t *testing.T) {
	r := &fakeRunner{callsPerRun: 3}
	m := newManager(t, r, "")
	e, _ := m.Create(spec(100))
	if _, err := m.db.Exec(`CREATE TRIGGER fail_usage BEFORE INSERT ON experiment_events WHEN NEW.kind = 'usage'
		BEGIN SELECT RAISE(ABORT, 'simulated disk failure'); END`); err != nil {
		t.Fatal(err)
	}
	m.Start(e.ID)
	f := waitStatus(t, m, e.ID, Failed)
	if r.requests.Load() != 1 || !strings.Contains(f.Reason, "persistence failure") {
		t.Fatalf("requests %d reason %q", r.requests.Load(), f.Reason)
	}
	// The failed settlement rolled back, so the reservation is still held,
	// and restart recovery charges it in full.
	if f.TokensReserved != 500 {
		t.Fatalf("reservation %d", f.TokensReserved)
	}
}

func TestRestartChargesOutstandingReservations(t *testing.T) {
	path := filepath.Join(t.TempDir(), "x.db")
	m := newManager(t, &fakeRunner{}, path)
	e, _ := m.Create(spec(10))
	if _, err := m.db.Exec(`UPDATE experiments SET status = 'running', tokens_reserved = 700, cost_reserved = 0.07 WHERE id = ?`, e.ID); err != nil {
		t.Fatal(err)
	}
	m2 := newManager(t, &fakeRunner{}, path)
	got, _ := m2.Get(e.ID)
	if got.TokensUsed != 700 || got.TokensReserved != 0 || math.Abs(got.CostUSD-0.07) > 1e-9 || got.Status != Paused {
		t.Fatalf("recovery: %+v", got)
	}
	events, _ := m2.Events(e.ID, 0, 100)
	var charged bool
	for _, ev := range events {
		charged = charged || (ev.Kind == "usage" && strings.Contains(ev.Text, "interrupted run"))
	}
	if !charged {
		t.Fatal("recovery must record the charge")
	}
}

func TestStaleMeterCannotReserve(t *testing.T) {
	m := newManager(t, &fakeRunner{}, "")
	e, _ := m.Create(spec(10))
	mt := &meter{m: m, id: e.ID, gen: 99, spec: e.Spec}
	if _, err := mt.Reserve(context.Background(), budget.Bound{InputTokens: 1, OutputTokens: 1}); !errors.Is(err, errFenced) {
		t.Fatalf("stale generation reserved: %v", err)
	}
}

// Opening a database that exists but is unusable fails NewManager instead
// of starting with an unknown state.
func TestRecoveryFailureIsReported(t *testing.T) {
	path := filepath.Join(t.TempDir(), "x.db")
	db, err := database.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := NewManager(db, &fakeRunner{}, nil, 1); err != nil {
		t.Fatal(err)
	}
	db.Exec(`CREATE TRIGGER fail_recover BEFORE UPDATE ON experiments BEGIN SELECT RAISE(ABORT, 'simulated failure'); END`)
	db.Exec(`INSERT INTO experiments (id, spec, status, created_at, tokens_reserved) VALUES ('x', '{}', 'running', '2026-01-01T00:00:00Z', 5)`)
	if _, err := NewManager(db, &fakeRunner{}, nil, 1); err == nil {
		t.Fatal("recovery failure must be reported")
	}
}

// Rapid start/pause/resume/stop cycles never run two workers at once, never
// lose the final state and never leave a reservation outstanding (A04).
func TestRapidLifecycleTransitions(t *testing.T) {
	r := &fakeRunner{callsPerRun: 2}
	m := newManager(t, r, "")
	e, _ := m.Create(spec(10_000))
	for i := 0; i < 60; i++ {
		if _, err := m.Start(e.ID); err != nil {
			t.Fatalf("start %d: %v", i, err)
		}
		if i%3 == 0 {
			time.Sleep(time.Millisecond)
		}
		if _, err := m.Pause(e.ID); err != nil && !errors.Is(err, ErrTransition) {
			t.Fatalf("pause %d: %v", i, err)
		}
		waitStatus(t, m, e.ID, Paused)
	}
	m.Start(e.ID)
	m.Stop(e.ID)
	final := waitStatus(t, m, e.ID, Stopped)
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		m.mu.Lock()
		n := len(m.runs)
		m.mu.Unlock()
		if n == 0 {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	got, _ := m.Get(e.ID)
	if r.maxActive.Load() != 1 || got.TokensReserved != 0 || got.Status != Stopped || final.Generation < 120 {
		t.Fatalf("maxActive %d reserved %d status %s generation %d", r.maxActive.Load(), got.TokensReserved, got.Status, final.Generation)
	}
}

// After a pause the old run's authorizer refuses orders, and the new run's
// accepts them (R04).
func TestAuthorizeRunFencesOrders(t *testing.T) {
	m := newManager(t, &fakeRunner{block: make(chan struct{})}, "")
	e, _ := m.Create(spec(100))
	started, _ := m.Start(e.ID)
	old := m.authorizeRun(e.ID, started.Generation)
	if err := old(context.Background()); err != nil {
		t.Fatalf("current run refused: %v", err)
	}
	m.Pause(e.ID)
	if err := old(context.Background()); !errors.Is(err, errStale) {
		t.Fatalf("paused run may still trade: %v", err)
	}
	m.Stop(e.ID)
}

// A settled reservation is not charged again at restart, and a release that
// would make the reservation negative fails instead (R04).
func TestNoDoubleChargeOrNegativeReservation(t *testing.T) {
	path := filepath.Join(t.TempDir(), "x.db")
	m := newManager(t, &fakeRunner{}, path)
	e, _ := m.Create(spec(10))
	m.db.Exec(`UPDATE experiments SET status = 'running', generation = 1 WHERE id = ?`, e.ID)
	mt := &meter{m: m, id: e.ID, gen: 1, spec: e.Spec}
	tk, err := mt.Reserve(context.Background(), budget.Bound{InputTokens: 100, OutputTokens: 100})
	if err != nil {
		t.Fatal(err)
	}
	if err := tk.Settle(budget.Completed, budget.Usage{Known: true, InputTokens: 30, OutputTokens: 20}); err != nil {
		t.Fatal(err)
	}
	m2 := newManager(t, &fakeRunner{}, path)
	got, _ := m2.Get(e.ID)
	if got.TokensUsed != 50 || got.TokensReserved != 0 {
		t.Fatalf("restart double-charged: used %d reserved %d", got.TokensUsed, got.TokensReserved)
	}
	// A forged second settlement of an already-released reservation.
	forged := &ticket{mt: &meter{m: m2, id: e.ID, gen: 1, spec: e.Spec}, tokens: 200, bound: budget.Bound{InputTokens: 100, OutputTokens: 100}}
	if err := forged.Settle(budget.Completed, budget.Usage{Known: true}); err == nil {
		t.Fatal("negative reservation accepted")
	}
	got, _ = m2.Get(e.ID)
	if got.TokensReserved != 0 || got.TokensUsed != 50 {
		t.Fatalf("state changed: %+v", got)
	}
}
