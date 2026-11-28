// Package experiment runs autonomous, bounded paper-research experiments: an
// operator starts an experiment once and the agent keeps working in
// scheduled cycles, without new chat messages, until a limit, a stop or a
// failure. Every cycle is recorded. Orders still go through the agent's
// tools and the execution gateway; this package grants no extra authority.
package experiment

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"

	"github.com/Lord1Egypt/atum/internal/agent"
	"github.com/Lord1Egypt/atum/internal/prompts"
)

// Status of an experiment.
type Status string

const (
	Created   Status = "created"
	Running   Status = "running"
	Paused    Status = "paused"
	Stopped   Status = "stopped"
	Completed Status = "completed"
	Failed    Status = "failed"
)

// Limits that bound an experiment. Zero values are replaced by defaults;
// values above the hard ceilings are rejected.
const (
	DefaultInterval = 60 * time.Second
	MinInterval     = 5 * time.Second
	DefaultMaxCycle = 60
	HardMaxCycles   = 10_000
	DefaultMaxRun   = time.Hour
	HardMaxRun      = 7 * 24 * time.Hour
	// DefaultMaxTokens and HardMaxTokens bound model tokens (input+output)
	// per experiment.
	DefaultMaxTokens = 200_000
	HardMaxTokens    = 50_000_000
	CycleTimeout     = 5 * time.Minute
	// MaxConsecutiveFailures fails the experiment instead of retrying forever.
	MaxConsecutiveFailures = 3
	maxEventText           = 4000
)

var (
	ErrNotFound   = errors.New("experiment: not found")
	ErrInvalid    = errors.New("experiment: invalid request")
	ErrTransition = errors.New("experiment: invalid state transition")
	ErrCapacity   = errors.New("experiment: too many running experiments")
)

// Spec is the immutable configuration chosen at creation.
type Spec struct {
	Name       string   `json:"name"`
	Objective  string   `json:"objective"`
	Venue      string   `json:"venue"`
	Symbols    []string `json:"symbols"`
	IntervalS  int      `json:"interval_seconds"`
	MaxCycles  int      `json:"max_cycles"`
	MaxMinutes int      `json:"max_minutes"`
	// MaxTokens is a hard budget of model input+output tokens.
	MaxTokens int `json:"max_tokens"`
	// TriggerMovePct, when > 0, starts a cycle early if a symbol's price
	// moved at least this percent since the last cycle (deterministic check,
	// no model call). 0 disables event triggers.
	TriggerMovePct float64 `json:"trigger_move_pct,omitempty"`
	// Persona selects the reviewed research prompt (internal/prompts).
	// PersonaVersion is set at creation to the content hash used, so the
	// record names the exact prompt; clients cannot choose it.
	Persona        string `json:"persona,omitempty"`
	PersonaVersion string `json:"persona_version,omitempty"`
	// MaxCostUSD is a hard spend cap computed from reported tokens and the
	// model's configured prices. Creating an experiment with a cap fails if
	// the price is unknown.
	MaxCostUSD float64 `json:"max_cost_usd,omitempty"`
}

// PricingFunc returns USD per input and output token for the configured
// model, and whether the prices are known.
type PricingFunc func() (in, out float64, known bool)

// PriceFunc returns the current price of a symbol on a venue; used by event
// triggers.
type PriceFunc func(ctx context.Context, venue, symbol string) (float64, error)

// Experiment is the persisted state.
type Experiment struct {
	ID         string     `json:"id"`
	Spec       Spec       `json:"spec"`
	Status     Status     `json:"status"`
	Reason     string     `json:"reason,omitempty"`
	Cycles     int        `json:"cycles"`
	Failures   int        `json:"consecutive_failures"`
	TokensUsed int        `json:"tokens_used"`
	CostUSD    float64    `json:"cost_usd"`
	LastCost   float64    `json:"last_cycle_cost_usd"`
	CreatedAt  time.Time  `json:"created_at"`
	StartedAt  *time.Time `json:"started_at,omitempty"`
	EndedAt    *time.Time `json:"ended_at,omitempty"`
}

// Event records one cycle or lifecycle change.
type Event struct {
	Seq       int64     `json:"seq"`
	Kind      string    `json:"kind"` // lifecycle | cycle | cycle_error
	Cycle     int       `json:"cycle,omitempty"`
	Trigger   string    `json:"trigger,omitempty"`
	Tools     []string  `json:"tools,omitempty"`
	Text      string    `json:"text,omitempty"`
	Model     string    `json:"model,omitempty"`
	Duration  int64     `json:"duration_ms,omitempty"`
	Tokens    int       `json:"tokens,omitempty"`
	CreatedAt time.Time `json:"created_at"`
}

// Runner is the agent interface used for cycles.
type Runner interface {
	Run(ctx context.Context, messages []agent.Message) (*agent.Response, error)
}

// Manager owns experiment state and the running loops.
type Manager struct {
	db          *sql.DB
	runner      Runner
	venues      func(string) bool
	maxRunning  int
	now         func() time.Time
	mu          sync.Mutex
	running     map[string]context.CancelFunc
	wg          sync.WaitGroup
	shutdown    bool
	minInterval time.Duration
	// unit scales Spec.IntervalS and MaxMinutes (seconds/minutes in
	// production; tests shrink it).
	unit time.Duration
	// prices and checkEvery drive event triggers.
	prices     PriceFunc
	checkEvery time.Duration
	pricing    PricingFunc
}

// SetPricing enables cost accounting and max_cost_usd enforcement.
func (m *Manager) SetPricing(f PricingFunc) { m.pricing = f }

// SetPriceFunc enables price-move triggers.
func (m *Manager) SetPriceFunc(f PriceFunc) { m.prices = f }

var schema = []string{
	`CREATE TABLE IF NOT EXISTS experiments (
		id TEXT PRIMARY KEY,
		spec TEXT NOT NULL,
		status TEXT NOT NULL,
		reason TEXT NOT NULL DEFAULT '',
		cycles INTEGER NOT NULL DEFAULT 0,
		failures INTEGER NOT NULL DEFAULT 0,
		created_at TEXT NOT NULL,
		started_at TEXT,
		ended_at TEXT
	)`,
	`CREATE TABLE IF NOT EXISTS experiment_events (
		seq INTEGER PRIMARY KEY AUTOINCREMENT,
		experiment_id TEXT NOT NULL REFERENCES experiments(id),
		kind TEXT NOT NULL,
		cycle INTEGER NOT NULL DEFAULT 0,
		trigger TEXT NOT NULL DEFAULT '',
		tools TEXT NOT NULL DEFAULT '[]',
		text TEXT NOT NULL DEFAULT '',
		model TEXT NOT NULL DEFAULT '',
		duration_ms INTEGER NOT NULL DEFAULT 0,
		created_at TEXT NOT NULL
	)`,
	`CREATE INDEX IF NOT EXISTS idx_experiment_events ON experiment_events(experiment_id, seq)`,
}

// columns added after the first schema; applied when missing.
var addedColumns = []struct{ table, column, ddl string }{
	{"experiments", "tokens_used", `ALTER TABLE experiments ADD COLUMN tokens_used INTEGER NOT NULL DEFAULT 0`},
	{"experiment_events", "tokens", `ALTER TABLE experiment_events ADD COLUMN tokens INTEGER NOT NULL DEFAULT 0`},
	{"experiments", "cost_usd", `ALTER TABLE experiments ADD COLUMN cost_usd REAL NOT NULL DEFAULT 0`},
	{"experiments", "last_cost_usd", `ALTER TABLE experiments ADD COLUMN last_cost_usd REAL NOT NULL DEFAULT 0`},
}

func ensureColumns(db *sql.DB) error {
	for _, c := range addedColumns {
		var n int
		if err := db.QueryRow(`SELECT COUNT(*) FROM pragma_table_info(?) WHERE name = ?`, c.table, c.column).Scan(&n); err != nil {
			return err
		}
		if n == 0 {
			if _, err := db.Exec(c.ddl); err != nil {
				return err
			}
		}
	}
	return nil
}

// NewManager creates the tables and recovers state after a restart: any
// experiment left running is marked paused and is never resumed
// automatically. venueOK reports whether a venue name is a virtual venue.
func NewManager(db *sql.DB, runner Runner, venueOK func(string) bool, maxRunning int) (*Manager, error) {
	for _, s := range schema {
		if _, err := db.Exec(s); err != nil {
			return nil, fmt.Errorf("experiment schema: %w", err)
		}
	}
	if err := ensureColumns(db); err != nil {
		return nil, fmt.Errorf("experiment schema: %w", err)
	}
	if maxRunning <= 0 {
		maxRunning = 2
	}
	m := &Manager{db: db, runner: runner, venues: venueOK, maxRunning: maxRunning,
		now: func() time.Time { return time.Now().UTC() }, running: map[string]context.CancelFunc{}, minInterval: MinInterval, unit: time.Second, checkEvery: 5 * time.Second}
	rows, err := db.Query(`SELECT id FROM experiments WHERE status = ?`, Running)
	if err != nil {
		return nil, err
	}
	var stale []string
	for rows.Next() {
		var id string
		rows.Scan(&id)
		stale = append(stale, id)
	}
	rows.Close()
	for _, id := range stale {
		if err := m.setStatus(id, Paused, "server restarted; resume explicitly"); err != nil {
			return nil, err
		}
		m.event(id, Event{Kind: "lifecycle", Text: "paused after server restart"})
	}
	return m, nil
}

// Create validates and stores a new experiment in the created state.
func (m *Manager) Create(spec Spec) (Experiment, error) {
	spec.Name = strings.TrimSpace(spec.Name)
	spec.Objective = strings.TrimSpace(spec.Objective)
	if spec.Name == "" || spec.Objective == "" || len(spec.Objective) > 2000 {
		return Experiment{}, fmt.Errorf("%w: name and an objective (max 2000 characters) are required", ErrInvalid)
	}
	if m.venues == nil || !m.venues(spec.Venue) {
		return Experiment{}, fmt.Errorf("%w: venue %q is not an ATUM virtual venue", ErrInvalid, spec.Venue)
	}
	if len(spec.Symbols) == 0 || len(spec.Symbols) > 50 {
		return Experiment{}, fmt.Errorf("%w: 1 to 50 symbols are required", ErrInvalid)
	}
	if spec.IntervalS == 0 {
		spec.IntervalS = int(DefaultInterval / time.Second)
	}
	if spec.MaxCycles == 0 {
		spec.MaxCycles = DefaultMaxCycle
	}
	if spec.MaxMinutes == 0 {
		spec.MaxMinutes = int(DefaultMaxRun / time.Minute)
	}
	if spec.MaxTokens == 0 {
		spec.MaxTokens = DefaultMaxTokens
	}
	persona, err := prompts.Resolve(spec.Persona)
	if err != nil {
		return Experiment{}, fmt.Errorf("%w: %v", ErrInvalid, err)
	}
	spec.Persona, spec.PersonaVersion = persona.Name, persona.Version
	if spec.MaxCostUSD < 0 || spec.MaxCostUSD > 10_000 {
		return Experiment{}, fmt.Errorf("%w: max_cost_usd must be between 0 (no cap) and 10000", ErrInvalid)
	}
	if spec.MaxCostUSD > 0 {
		if m.pricing == nil {
			return Experiment{}, fmt.Errorf("%w: max_cost_usd needs model prices, but no pricing is configured", ErrInvalid)
		}
		if _, _, known := m.pricing(); !known {
			return Experiment{}, fmt.Errorf("%w: the model's price is unknown; set price_input_per_mtok and price_output_per_mtok for its provider", ErrInvalid)
		}
	}
	if spec.TriggerMovePct != 0 && (spec.TriggerMovePct < 0.05 || spec.TriggerMovePct > 50) {
		return Experiment{}, fmt.Errorf("%w: trigger_move_pct must be 0 (off) or between 0.05 and 50", ErrInvalid)
	}
	if spec.MaxTokens < 0 || spec.MaxTokens > HardMaxTokens {
		return Experiment{}, fmt.Errorf("%w: max_tokens must be between 1 and %d", ErrInvalid, HardMaxTokens)
	}
	if time.Duration(spec.IntervalS)*m.unit < m.minInterval || spec.MaxCycles < 0 || spec.MaxCycles > HardMaxCycles ||
		spec.MaxMinutes < 0 || time.Duration(spec.MaxMinutes)*time.Minute > HardMaxRun {
		return Experiment{}, fmt.Errorf("%w: interval >= %s, max_cycles <= %d, max_minutes <= %d", ErrInvalid,
			m.minInterval, HardMaxCycles, int(HardMaxRun/time.Minute))
	}
	e := Experiment{ID: uuid.NewString(), Spec: spec, Status: Created, CreatedAt: m.now()}
	raw, _ := json.Marshal(spec)
	if _, err := m.db.Exec(`INSERT INTO experiments (id, spec, status, created_at) VALUES (?, ?, ?, ?)`,
		e.ID, string(raw), e.Status, e.CreatedAt.Format(time.RFC3339Nano)); err != nil {
		return Experiment{}, err
	}
	m.event(e.ID, Event{Kind: "lifecycle", Text: "created"})
	return e, nil
}

// Get returns one experiment.
func (m *Manager) Get(id string) (Experiment, error) {
	return m.scan(m.db.QueryRow(`SELECT id, spec, status, reason, cycles, failures, tokens_used, cost_usd, last_cost_usd, created_at, started_at, ended_at FROM experiments WHERE id = ?`, id))
}

// List returns all experiments, newest first.
func (m *Manager) List() ([]Experiment, error) {
	rows, err := m.db.Query(`SELECT id, spec, status, reason, cycles, failures, tokens_used, cost_usd, last_cost_usd, created_at, started_at, ended_at FROM experiments ORDER BY created_at DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Experiment{}
	for rows.Next() {
		e, err := m.scan(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

func (m *Manager) scan(row interface{ Scan(...any) error }) (Experiment, error) {
	var e Experiment
	var spec, created string
	var started, ended sql.NullString
	if err := row.Scan(&e.ID, &spec, &e.Status, &e.Reason, &e.Cycles, &e.Failures, &e.TokensUsed, &e.CostUSD, &e.LastCost, &created, &started, &ended); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return Experiment{}, ErrNotFound
		}
		return Experiment{}, err
	}
	json.Unmarshal([]byte(spec), &e.Spec)
	e.CreatedAt, _ = time.Parse(time.RFC3339Nano, created)
	if started.Valid {
		t, _ := time.Parse(time.RFC3339Nano, started.String)
		e.StartedAt = &t
	}
	if ended.Valid {
		t, _ := time.Parse(time.RFC3339Nano, ended.String)
		e.EndedAt = &t
	}
	return e, nil
}

// Events returns an experiment's events after a sequence number.
func (m *Manager) Events(id string, after int64, limit int) ([]Event, error) {
	if limit <= 0 || limit > 500 {
		limit = 100
	}
	rows, err := m.db.Query(`SELECT seq, kind, cycle, trigger, tools, text, model, duration_ms, tokens, created_at
		FROM experiment_events WHERE experiment_id = ? AND seq > ? ORDER BY seq LIMIT ?`, id, after, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Event{}
	for rows.Next() {
		var ev Event
		var tools, created string
		if err := rows.Scan(&ev.Seq, &ev.Kind, &ev.Cycle, &ev.Trigger, &tools, &ev.Text, &ev.Model, &ev.Duration, &ev.Tokens, &created); err != nil {
			return nil, err
		}
		json.Unmarshal([]byte(tools), &ev.Tools)
		ev.CreatedAt, _ = time.Parse(time.RFC3339Nano, created)
		out = append(out, ev)
	}
	return out, rows.Err()
}

// Start (or resume) runs an experiment's loop. Allowed from created or paused.
func (m *Manager) Start(id string) (Experiment, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.shutdown {
		return Experiment{}, fmt.Errorf("%w: server is shutting down", ErrTransition)
	}
	e, err := m.Get(id)
	if err != nil {
		return Experiment{}, err
	}
	if e.Status != Created && e.Status != Paused {
		return Experiment{}, fmt.Errorf("%w: cannot start from %s", ErrTransition, e.Status)
	}
	if len(m.running) >= m.maxRunning {
		return Experiment{}, fmt.Errorf("%w (limit %d)", ErrCapacity, m.maxRunning)
	}
	now := m.now()
	if e.StartedAt == nil {
		if _, err := m.db.Exec(`UPDATE experiments SET started_at = ? WHERE id = ?`, now.Format(time.RFC3339Nano), id); err != nil {
			return Experiment{}, err
		}
		e.StartedAt = &now
	}
	if err := m.setStatus(id, Running, ""); err != nil {
		return Experiment{}, err
	}
	m.event(id, Event{Kind: "lifecycle", Text: "started"})
	ctx, cancel := context.WithCancel(context.Background())
	m.running[id] = cancel
	m.wg.Add(1)
	go m.loop(ctx, id, e)
	return m.Get(id)
}

// Pause stops scheduling cycles; an in-flight cycle is cancelled.
func (m *Manager) Pause(id string) (Experiment, error) {
	return m.halt(id, Paused, "paused by operator")
}

// Stop ends an experiment permanently; an in-flight cycle is cancelled.
func (m *Manager) Stop(id string) (Experiment, error) {
	return m.halt(id, Stopped, "stopped by operator")
}

func (m *Manager) halt(id string, to Status, reason string) (Experiment, error) {
	m.mu.Lock()
	e, err := m.Get(id)
	if err != nil {
		m.mu.Unlock()
		return Experiment{}, err
	}
	allowed := e.Status == Running || (to == Stopped && (e.Status == Paused || e.Status == Created))
	if !allowed {
		m.mu.Unlock()
		return Experiment{}, fmt.Errorf("%w: cannot %s from %s", ErrTransition, to, e.Status)
	}
	if cancel, ok := m.running[id]; ok {
		cancel()
		delete(m.running, id)
	}
	err = m.setStatus(id, to, reason)
	m.mu.Unlock()
	if err != nil {
		return Experiment{}, err
	}
	m.event(id, Event{Kind: "lifecycle", Text: reason})
	return m.Get(id)
}

// Shutdown pauses all running experiments and waits for their loops.
func (m *Manager) Shutdown() {
	m.mu.Lock()
	m.shutdown = true
	ids := make([]string, 0, len(m.running))
	for id, cancel := range m.running {
		cancel()
		ids = append(ids, id)
	}
	m.running = map[string]context.CancelFunc{}
	m.mu.Unlock()
	m.wg.Wait()
	for _, id := range ids {
		m.setStatus(id, Paused, "server shutdown; resume explicitly")
		m.event(id, Event{Kind: "lifecycle", Text: "paused at server shutdown"})
	}
}

func (m *Manager) loop(ctx context.Context, id string, e Experiment) {
	defer m.wg.Done()
	interval := time.Duration(e.Spec.IntervalS) * m.unit
	deadline := e.StartedAt.Add(time.Duration(e.Spec.MaxMinutes) * 60 * m.unit)
	trigger := "start"
	timer := time.NewTimer(0)
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
		}
		cur, err := m.Get(id)
		if err != nil || cur.Status != Running {
			return
		}
		if cur.Cycles >= cur.Spec.MaxCycles {
			m.finish(id, Completed, fmt.Sprintf("reached max_cycles %d", cur.Spec.MaxCycles))
			return
		}
		if !m.now().Before(deadline) {
			m.finish(id, Completed, fmt.Sprintf("reached max_minutes %d", cur.Spec.MaxMinutes))
			return
		}
		// Reserve the last cycle's cost before dispatching the next one.
		if cur.Spec.MaxCostUSD > 0 && cur.CostUSD+cur.LastCost >= cur.Spec.MaxCostUSD {
			m.finish(id, Completed, fmt.Sprintf("cost budget reached: spent $%.4f of $%.2f (next cycle reserved $%.4f)",
				cur.CostUSD, cur.Spec.MaxCostUSD, cur.LastCost))
			return
		}
		if cur.TokensUsed >= cur.Spec.MaxTokens {
			m.finish(id, Completed, fmt.Sprintf("token budget exhausted: used %d of %d", cur.TokensUsed, cur.Spec.MaxTokens))
			return
		}
		if !m.cycle(ctx, cur, trigger) {
			m.finish(id, Paused, "provider reported no token usage; the budget cannot be enforced, so the experiment was paused")
			return
		}
		if ctx.Err() != nil {
			return
		}
		if after, err := m.Get(id); err == nil && after.Failures >= MaxConsecutiveFailures {
			m.finish(id, Failed, fmt.Sprintf("%d consecutive cycle failures", after.Failures))
			return
		}
		var ok bool
		if trigger, ok = m.wait(ctx, cur, interval); !ok {
			return
		}
		timer.Reset(0)
	}
}

// wait sleeps until the next scheduled cycle, or earlier when a watched
// symbol moves by Spec.TriggerMovePct since this cycle. Early triggers are
// debounced: at least a quarter of the interval (and MinInterval) must pass.
func (m *Manager) wait(ctx context.Context, e Experiment, interval time.Duration) (string, bool) {
	start := m.now()
	scheduled := start.Add(interval)
	ref := map[string]float64{}
	if e.Spec.TriggerMovePct > 0 && m.prices != nil {
		for _, s := range e.Spec.Symbols {
			if p, err := m.prices(ctx, e.Spec.Venue, s); err == nil && p > 0 {
				ref[s] = p
			}
		}
	}
	minGap := interval / 4
	if minGap < m.minInterval {
		minGap = m.minInterval
	}
	check := m.checkEvery
	if check > interval {
		check = interval
	}
	ticker := time.NewTicker(check)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return "", false
		case <-ticker.C:
		}
		now := m.now()
		if !now.Before(scheduled) {
			return "scheduled", true
		}
		if len(ref) == 0 || now.Sub(start) < minGap {
			continue
		}
		for _, s := range e.Spec.Symbols {
			base, ok := ref[s]
			if !ok {
				continue
			}
			p, err := m.prices(ctx, e.Spec.Venue, s)
			if err != nil || p <= 0 {
				continue
			}
			move := (p - base) / base * 100
			if move >= e.Spec.TriggerMovePct || -move >= e.Spec.TriggerMovePct {
				return fmt.Sprintf("price_move: %s %+.2f%% since last cycle", s, move), true
			}
		}
	}
}

// finish ends a run from inside its loop. It is a no-op if an operator
// already halted the experiment, so a stop is never overwritten.
func (m *Manager) finish(id string, to Status, reason string) {
	m.mu.Lock()
	if _, ok := m.running[id]; !ok {
		m.mu.Unlock()
		return
	}
	delete(m.running, id)
	m.setStatus(id, to, reason)
	m.mu.Unlock()
	m.event(id, Event{Kind: "lifecycle", Text: reason})
}

// cycle runs one bounded agent turn. The agent gets a compact task contract,
// not the full history: objective, account, symbols, cycle number, limits.
// It returns false when the provider reported no usage, so the token budget
// cannot be enforced; unknown usage is never treated as free.
func (m *Manager) cycle(ctx context.Context, e Experiment, trigger string) bool {
	n := e.Cycles + 1
	persona, err := prompts.Resolve(e.Spec.Persona)
	if err != nil || (e.Spec.PersonaVersion != "" && persona.Version != e.Spec.PersonaVersion) {
		// The reviewed prompt changed after the experiment was created. An
		// experiment must not silently switch prompt versions mid-run.
		m.db.Exec(`UPDATE experiments SET cycles = cycles + 1, failures = failures + 1 WHERE id = ?`, e.ID)
		m.event(e.ID, Event{Kind: "cycle_error", Cycle: n, Trigger: trigger, Text: fmt.Sprintf(
			"persona %q version %s is no longer available; create a successor experiment", e.Spec.Persona, e.Spec.PersonaVersion)})
		return true
	}
	contract := fmt.Sprintf("## Research contract (persona %s, version %s)\n%s\n## Task\n", persona.Name, persona.Version, persona.Text)
	prompt := contract + fmt.Sprintf(`Autonomous research cycle %d of at most %d for experiment %q (trigger: %s).
Objective: %s
Fictional account (virtual venue): %s
Authorized symbols: %s
Use tools to observe current data for these symbols on venue %q. Decide one of: observe, investigate, maintain, reduce/close a virtual position, propose a virtual order, or abstain. Abstaining is correct when there is no evidence-backed opportunity. Every order is fictional and is checked by the execution gateway. Reply with a short decision summary, the evidence used and the next condition to review.`,
		n, e.Spec.MaxCycles, e.Spec.Name, trigger, e.Spec.Objective, e.Spec.Venue, strings.Join(e.Spec.Symbols, ", "), e.Spec.Venue)

	cctx, cancel := context.WithTimeout(ctx, CycleTimeout)
	defer cancel()
	start := m.now()
	resp, err := m.runner.Run(cctx, []agent.Message{{Role: "user", Content: prompt}})
	dur := m.now().Sub(start).Milliseconds()
	if ctx.Err() != nil {
		m.event(e.ID, Event{Kind: "cycle_error", Cycle: n, Trigger: trigger, Text: "cancelled", Duration: dur})
		return true
	}
	if err != nil {
		m.db.Exec(`UPDATE experiments SET cycles = cycles + 1, failures = failures + 1 WHERE id = ?`, e.ID)
		m.event(e.ID, Event{Kind: "cycle_error", Cycle: n, Trigger: trigger, Text: err.Error(), Duration: dur})
		return true
	}
	var tools []string
	for _, t := range resp.ToolsUsed {
		tools = append(tools, t.Name)
	}
	tokens, cost := 0, 0.0
	if resp.Usage != nil {
		tokens = resp.Usage.InputTokens + resp.Usage.OutputTokens
		if m.pricing != nil {
			if in, out, known := m.pricing(); known {
				cost = float64(resp.Usage.InputTokens)*in + float64(resp.Usage.OutputTokens)*out
			}
		}
	}
	m.db.Exec(`UPDATE experiments SET cycles = cycles + 1, failures = 0, tokens_used = tokens_used + ?,
		cost_usd = cost_usd + ?, last_cost_usd = ? WHERE id = ?`, tokens, cost, cost, e.ID)
	m.event(e.ID, Event{Kind: "cycle", Cycle: n, Trigger: trigger, Tools: tools, Text: resp.Content, Model: resp.Model,
		Duration: dur, Tokens: tokens})
	return resp.Usage != nil
}

func (m *Manager) setStatus(id string, s Status, reason string) error {
	var ended any
	if s == Stopped || s == Completed || s == Failed {
		ended = m.now().Format(time.RFC3339Nano)
	}
	_, err := m.db.Exec(`UPDATE experiments SET status = ?, reason = ?, ended_at = COALESCE(?, ended_at) WHERE id = ?`, s, reason, ended, id)
	return err
}

func (m *Manager) event(id string, ev Event) {
	if len(ev.Text) > maxEventText {
		ev.Text = ev.Text[:maxEventText] + "..."
	}
	tools, _ := json.Marshal(ev.Tools)
	if ev.Tools == nil {
		tools = []byte("[]")
	}
	m.db.Exec(`INSERT INTO experiment_events (experiment_id, kind, cycle, trigger, tools, text, model, duration_ms, tokens, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`, id, ev.Kind, ev.Cycle, ev.Trigger, string(tools), ev.Text, ev.Model, ev.Duration,
		ev.Tokens, m.now().Format(time.RFC3339Nano))
}
