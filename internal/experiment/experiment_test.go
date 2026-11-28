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
	"github.com/Lord1Egypt/atum/internal/budget"
	"github.com/Lord1Egypt/atum/internal/config"
	"github.com/Lord1Egypt/atum/internal/database"
	"github.com/Lord1Egypt/atum/internal/prompts"
	"github.com/Lord1Egypt/atum/internal/risk"
)

// fakeRunner simulates the agent: each Run makes callsPerRun metered
// "provider requests" through the budget meter in the context, exactly like
// agent.providerCall (reserve the bound, then settle).
type fakeRunner struct {
	callsPerRun int
	bound       budget.Bound
	usage       *budget.Usage // nil = default known usage (100 in, 50 out)
	outcome     budget.Outcome
	block       chan struct{} // when set, Run blocks until ctx is done or this closes
	ignoreCtx   bool          // keep blocking after cancellation (a stuck worker)
	fail        bool

	calls     atomic.Int32 // Run invocations
	requests  atomic.Int32 // metered requests sent
	active    atomic.Int32
	maxActive atomic.Int32
	mu        sync.Mutex
	prompts   []string
}

func (f *fakeRunner) Run(ctx context.Context, msgs []agent.Message) (*agent.Response, error) {
	n := f.active.Add(1)
	defer f.active.Add(-1)
	for {
		old := f.maxActive.Load()
		if n <= old || f.maxActive.CompareAndSwap(old, n) {
			break
		}
	}
	f.calls.Add(1)
	f.mu.Lock()
	f.prompts = append(f.prompts, msgs[len(msgs)-1].Content)
	f.mu.Unlock()
	if f.block != nil {
		if f.ignoreCtx {
			<-f.block
		} else {
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-f.block:
			}
		}
	}
	if f.fail {
		return nil, errors.New("provider unavailable")
	}
	u := budget.Usage{Known: true, InputTokens: 100, OutputTokens: 50}
	if f.usage != nil {
		u = *f.usage
	}
	bound := f.bound
	if bound.OutputTokens == 0 {
		bound = budget.Bound{InputTokens: 300, OutputTokens: 200}
	}
	calls := f.callsPerRun
	if calls == 0 {
		calls = 1
	}
	var total agent.Usage
	if m := budget.FromContext(ctx); m != nil {
		for i := 0; i < calls; i++ {
			tk, err := m.Reserve(ctx, bound)
			if err != nil {
				return nil, err
			}
			f.requests.Add(1)
			outcome := f.outcome
			if outcome == budget.NotSent {
				outcome = budget.Completed
			}
			if err := tk.Settle(outcome, u); err != nil {
				return nil, err
			}
			total.InputTokens += int(u.InputTokens)
			total.OutputTokens += int(u.OutputTokens)
		}
	}
	return &agent.Response{Content: "abstain: no edge", Model: "fake", ToolsUsed: []agent.ToolCall{{Name: "get_price"}}, Usage: &total}, nil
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

// A database created by the first experiment schema gains the new columns
// without losing rows.
func TestSchemaUpgradeAddsColumns(t *testing.T) {
	path := filepath.Join(t.TempDir(), "old.db")
	db, err := database.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range []string{
		`CREATE TABLE experiments (id TEXT PRIMARY KEY, spec TEXT NOT NULL, status TEXT NOT NULL, reason TEXT NOT NULL DEFAULT '',
			cycles INTEGER NOT NULL DEFAULT 0, failures INTEGER NOT NULL DEFAULT 0, created_at TEXT NOT NULL, started_at TEXT, ended_at TEXT)`,
		`CREATE TABLE experiment_events (seq INTEGER PRIMARY KEY AUTOINCREMENT, experiment_id TEXT NOT NULL, kind TEXT NOT NULL,
			cycle INTEGER NOT NULL DEFAULT 0, trigger TEXT NOT NULL DEFAULT '', tools TEXT NOT NULL DEFAULT '[]', text TEXT NOT NULL DEFAULT '',
			model TEXT NOT NULL DEFAULT '', duration_ms INTEGER NOT NULL DEFAULT 0, created_at TEXT NOT NULL)`,
		`INSERT INTO experiments (id, spec, status, created_at) VALUES ('old', '{"name":"o"}', 'stopped', '2026-01-01T00:00:00Z')`,
	} {
		if _, err := db.Exec(s); err != nil {
			t.Fatal(err)
		}
	}
	db.Close()
	m := newManager(t, &fakeRunner{}, path)
	e, err := m.Get("old")
	if err != nil || e.Spec.Name != "o" || e.TokensUsed != 0 {
		t.Fatalf("old row after upgrade: %+v %v", e, err)
	}
}

func TestPriceMoveTriggersEarlyCycle(t *testing.T) {
	r := &fakeRunner{}
	m := newManager(t, r, "")
	m.checkEvery = time.Millisecond
	var price atomic.Int64
	price.Store(10000)
	m.SetPriceFunc(func(_ context.Context, venue, symbol string) (float64, error) {
		return float64(price.Load()), nil
	})
	sp := spec(10)
	sp.IntervalS = 8_000 // 8 s at the test unit; debounce is 2 s, so only a trigger starts cycle 2 early
	sp.TriggerMovePct = 1
	e, err := m.Create(sp)
	if err != nil {
		t.Fatal(err)
	}
	m.Start(e.ID)
	for r.calls.Load() < 1 {
		time.Sleep(time.Millisecond)
	}
	price.Store(10050) // +0.5%: below the threshold
	time.Sleep(100 * time.Millisecond)
	if r.calls.Load() != 1 {
		t.Fatalf("sub-threshold move triggered a cycle")
	}
	price.Store(10200) // +2%
	triggered := time.Now()
	deadline := triggered.Add(6 * time.Second)
	for r.calls.Load() < 2 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if r.calls.Load() < 2 {
		t.Fatal("price move did not trigger a cycle before the 8 s schedule")
	}
	// Wait for cycle 2 to be recorded before stopping; stopping mid-cycle
	// would (correctly) record it as cancelled.
	var got string
	for end := time.Now().Add(5 * time.Second); got == "" && time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
		events, _ := m.Events(e.ID, 0, 100)
		for _, ev := range events {
			if ev.Kind == "cycle" && ev.Cycle == 2 {
				got = ev.Trigger
			}
		}
	}
	m.Stop(e.ID)
	// Relative to the price observed after the last cycle (10000 or 10050).
	if !strings.HasPrefix(got, "price_move: BTC/USDT +") || !strings.HasSuffix(got, "since last cycle") {
		t.Fatalf("trigger %q", got)
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if !strings.Contains(r.prompts[1], "trigger: price_move") {
		t.Fatalf("prompt does not state the trigger: %s", r.prompts[1])
	}
	bad := spec(1)
	bad.TriggerMovePct = 0.001
	if _, err := m.Create(bad); !errors.Is(err, ErrInvalid) {
		t.Fatalf("tiny threshold must be rejected: %v", err)
	}
}

func TestPersonaPromptAndVersionRecorded(t *testing.T) {
	r := &fakeRunner{}
	m := newManager(t, r, "")
	sp := spec(1)
	sp.Persona = "calm"
	sp.PersonaVersion = "client-chosen" // must be overwritten
	e, err := m.Create(sp)
	if err != nil {
		t.Fatal(err)
	}
	want, _ := prompts.Resolve("calm")
	if e.Spec.Persona != "calm" || e.Spec.PersonaVersion != want.Version {
		t.Fatalf("persona record %q %q", e.Spec.Persona, e.Spec.PersonaVersion)
	}
	m.Start(e.ID)
	waitStatus(t, m, e.ID, Completed)
	r.mu.Lock()
	p := r.prompts[0]
	r.mu.Unlock()
	if !strings.Contains(p, "persona calm, version "+want.Version) || !strings.Contains(p, "Persona: calm") || !strings.Contains(p, "## Task") {
		t.Fatalf("prompt lacks the persona contract:\n%s", p)
	}

	def, _ := m.Create(spec(1))
	if def.Spec.Persona != prompts.DefaultPersona {
		t.Fatalf("default persona %q", def.Spec.Persona)
	}
	bad := spec(1)
	bad.Persona = "yolo"
	if _, err := m.Create(bad); !errors.Is(err, ErrInvalid) {
		t.Fatalf("unknown persona: %v", err)
	}

	// A stored version that no longer matches the reviewed prompt is refused.
	stale, _ := m.Create(spec(1))
	m.db.Exec(`UPDATE experiments SET spec = json_set(spec, '$.persona_version', 'deadbeef0000') WHERE id = ?`, stale.ID)
	m.Start(stale.ID)
	f := waitStatus(t, m, stale.ID, Completed)
	events, _ := m.Events(stale.ID, 0, 100)
	var refused bool
	for _, ev := range events {
		refused = refused || (ev.Kind == "cycle_error" && strings.Contains(ev.Text, "no longer available"))
	}
	if !refused || f.Failures != 1 {
		t.Fatalf("stale prompt version must not run: failures %d events %+v", f.Failures, events)
	}
}
