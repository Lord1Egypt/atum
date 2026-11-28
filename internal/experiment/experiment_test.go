package experiment

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Lord1Egypt/atum/internal/adapter"
	"github.com/Lord1Egypt/atum/internal/adapter/simulation"
	"github.com/Lord1Egypt/atum/internal/agent"
	"github.com/Lord1Egypt/atum/internal/config"
	"github.com/Lord1Egypt/atum/internal/database"
	"github.com/Lord1Egypt/atum/internal/risk"
)

type fakeRunner struct {
	calls   atomic.Int32
	block   chan struct{} // when set, Run blocks until ctx is done or this closes
	fail    bool
	mu      sync.Mutex
	prompts []string
}

func (f *fakeRunner) Run(ctx context.Context, msgs []agent.Message) (*agent.Response, error) {
	f.calls.Add(1)
	f.mu.Lock()
	f.prompts = append(f.prompts, msgs[len(msgs)-1].Content)
	f.mu.Unlock()
	if f.block != nil {
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-f.block:
		}
	}
	if f.fail {
		return nil, errors.New("provider unavailable")
	}
	return &agent.Response{Content: "abstain: no edge", Model: "fake", ToolsUsed: []agent.ToolCall{{Name: "get_price"}}}, nil
}

func newManager(t *testing.T, r Runner, path string) *Manager {
	t.Helper()
	if path == "" {
		path = filepath.Join(t.TempDir(), "x.db")
	}
	db, err := database.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	m, err := NewManager(db, r, func(v string) bool { return v == "paper" }, 2)
	if err != nil {
		t.Fatal(err)
	}
	m.unit = time.Millisecond
	m.minInterval = time.Millisecond
	return m
}

func spec(cycles int) Spec {
	return Spec{Name: "t", Objective: "test", Venue: "paper", Symbols: []string{"BTC/USDT"}, IntervalS: 10, MaxCycles: cycles, MaxMinutes: 1000}
}

func waitStatus(t *testing.T, m *Manager, id string, want Status) Experiment {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		e, err := m.Get(id)
		if err == nil && e.Status == want {
			return e
		}
		time.Sleep(5 * time.Millisecond)
	}
	e, _ := m.Get(id)
	t.Fatalf("status %s (%s), want %s", e.Status, e.Reason, want)
	return e
}

func TestRunsCyclesWithoutUserMessagesUntilMaxCycles(t *testing.T) {
	r := &fakeRunner{}
	m := newManager(t, r, "")
	e, err := m.Create(spec(4))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := m.Start(e.ID); err != nil {
		t.Fatal(err)
	}
	done := waitStatus(t, m, e.ID, Completed)
	if done.Cycles != 4 || r.calls.Load() != 4 || !strings.Contains(done.Reason, "max_cycles") {
		t.Fatalf("cycles %d calls %d reason %q", done.Cycles, r.calls.Load(), done.Reason)
	}
	events, _ := m.Events(e.ID, 0, 100)
	var cycles int
	for _, ev := range events {
		if ev.Kind == "cycle" {
			cycles++
			if len(ev.Tools) != 1 || ev.Text == "" {
				t.Fatalf("cycle event not recorded fully: %+v", ev)
			}
		}
	}
	if cycles != 4 {
		t.Fatalf("recorded %d cycle events", cycles)
	}
	if !strings.Contains(r.prompts[0], "BTC/USDT") || !strings.Contains(r.prompts[0], "Abstaining is correct") {
		t.Fatalf("task contract missing: %s", r.prompts[0])
	}
	if _, err := m.Start(e.ID); !errors.Is(err, ErrTransition) {
		t.Fatalf("completed experiment must not restart: %v", err)
	}
}

func TestPauseResumeStopCancelsInFlight(t *testing.T) {
	r := &fakeRunner{block: make(chan struct{})}
	m := newManager(t, r, "")
	e, _ := m.Create(spec(100))
	m.Start(e.ID)
	for r.calls.Load() == 0 {
		time.Sleep(time.Millisecond)
	}
	if _, err := m.Pause(e.ID); err != nil {
		t.Fatal(err)
	}
	paused := waitStatus(t, m, e.ID, Paused)
	if paused.Cycles != 0 {
		t.Fatalf("cancelled cycle must not count: %d", paused.Cycles)
	}
	calls := r.calls.Load()
	time.Sleep(50 * time.Millisecond)
	if r.calls.Load() != calls {
		t.Fatal("paused experiment kept running")
	}
	close(r.block)
	if _, err := m.Start(e.ID); err != nil {
		t.Fatalf("resume: %v", err)
	}
	for r.calls.Load() < calls+2 {
		time.Sleep(time.Millisecond)
	}
	if _, err := m.Stop(e.ID); err != nil {
		t.Fatal(err)
	}
	stopped := waitStatus(t, m, e.ID, Stopped)
	if stopped.EndedAt == nil {
		t.Fatal("stopped experiment needs ended_at")
	}
	n := r.calls.Load()
	time.Sleep(50 * time.Millisecond)
	if r.calls.Load() != n {
		t.Fatal("stopped experiment kept running")
	}
	if _, err := m.Pause(e.ID); !errors.Is(err, ErrTransition) {
		t.Fatalf("pause after stop: %v", err)
	}
}

func TestFailsAfterConsecutiveErrors(t *testing.T) {
	r := &fakeRunner{fail: true}
	m := newManager(t, r, "")
	e, _ := m.Create(spec(100))
	m.Start(e.ID)
	f := waitStatus(t, m, e.ID, Failed)
	if r.calls.Load() != MaxConsecutiveFailures || f.Failures != MaxConsecutiveFailures {
		t.Fatalf("calls %d failures %d", r.calls.Load(), f.Failures)
	}
}

func TestRestartPausesRunningExperiments(t *testing.T) {
	path := filepath.Join(t.TempDir(), "x.db")
	r := &fakeRunner{block: make(chan struct{})}
	m := newManager(t, r, path)
	e, _ := m.Create(spec(100))
	m.Start(e.ID)
	for r.calls.Load() == 0 {
		time.Sleep(time.Millisecond)
	}
	// Simulate a crash: a second manager opens the same database while the
	// first never shut down cleanly.
	r2 := &fakeRunner{}
	m2 := newManager(t, r2, path)
	got, _ := m2.Get(e.ID)
	if got.Status != Paused || !strings.Contains(got.Reason, "resume explicitly") {
		t.Fatalf("after restart: %s %q", got.Status, got.Reason)
	}
	time.Sleep(30 * time.Millisecond)
	if r2.calls.Load() != 0 {
		t.Fatal("restart must not resume automatically")
	}
	m.Shutdown()
}

func TestValidationAndCapacity(t *testing.T) {
	m := newManager(t, &fakeRunner{block: make(chan struct{})}, "")
	bad := []Spec{
		{Name: "", Objective: "x", Venue: "paper", Symbols: []string{"A"}},
		{Name: "n", Objective: "x", Venue: "binance", Symbols: []string{"A"}},
		{Name: "n", Objective: "x", Venue: "paper"},
		{Name: "n", Objective: "x", Venue: "paper", Symbols: []string{"A"}, MaxCycles: HardMaxCycles + 1},
	}
	for _, s := range bad {
		if _, err := m.Create(s); !errors.Is(err, ErrInvalid) {
			t.Errorf("%+v: %v", s, err)
		}
	}
	var ids []string
	for i := 0; i < 3; i++ {
		e, err := m.Create(spec(10))
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, e.ID)
	}
	m.Start(ids[0])
	m.Start(ids[1])
	if _, err := m.Start(ids[2]); !errors.Is(err, ErrCapacity) {
		t.Fatalf("third run must hit capacity: %v", err)
	}
	m.Shutdown()
	for _, id := range ids[:2] {
		if e, _ := m.Get(id); e.Status != Paused {
			t.Fatalf("shutdown must pause running experiments, got %s", e.Status)
		}
	}
}

// End to end with the real agent, scripted mock provider and execution
// gateway: an experiment trades the fictional account with no chat input, and
// stopping it prevents further orders.
func TestExperimentWithMockAgentAndGateway(t *testing.T) {
	sim := simulation.New("paper", 10000)
	sim.SetPrice("BTC/USDT", 50000)
	cfg, _ := config.Load("")
	cfg.Agent.Model.Primary = "mock/fixture-agent"
	cfg.Agent.Watchlist = []string{"BTC/USDT"}
	ag := agent.New(cfg, map[string]adapter.TradingAdapter{"paper": sim}, risk.NewEngine(risk.DefaultLimits()), nil, nil, nil)

	m := newManager(t, ag, "")
	e, _ := m.Create(spec(3))
	m.Start(e.ID)
	waitStatus(t, m, e.ID, Completed)
	pos, _ := sim.GetPositions(context.Background())
	if len(pos) != 1 || pos[0].Size < 0.0059 || pos[0].Size > 0.0061 {
		t.Fatalf("three scripted cycles should hold about 0.006 BTC, got %+v", pos)
	}
}
