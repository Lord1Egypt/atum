// Package experiment runs autonomous, bounded paper-research experiments: an
// operator starts an experiment once and the agent keeps working in
// scheduled cycles, without new chat messages, until a limit, a stop or a
// failure. Every cycle is recorded. Orders still go through the agent's
// tools and the execution gateway; this package grants no extra authority.
//
// Safety properties:
//   - Budgets are enforced per provider request (see meter.go): a request
//     whose worst case does not fit is never sent.
//   - Each run has a generation; every write from a run is fenced by it, so
//     a stale worker can never modify a newer run's state, and a new run
//     starts only after the previous worker has exited.
//   - Every database write is checked; persistence failures stop the run.
package experiment

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"

	"github.com/Lord1Egypt/atum/internal/agent"
	"github.com/Lord1Egypt/atum/internal/budget"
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
	// defaultJoinTimeout bounds how long Start waits for a previous worker.
	defaultJoinTimeout = 30 * time.Second
)

var (
	ErrNotFound   = errors.New("experiment: not found")
	ErrInvalid    = errors.New("experiment: invalid request")
	ErrTransition = errors.New("experiment: invalid state transition")
	ErrCapacity   = errors.New("experiment: too many running experiments")
	// errStale means a write came from a superseded run generation.
	errStale = errors.New("experiment: stale run generation")
	// ErrPersistence wraps database failures; the run stops (fail closed).
	ErrPersistence = errors.New("experiment: persistence failure")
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
	// model's configured prices. Creating or starting an experiment with a
	// cap fails if the price is unknown.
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
	ID             string     `json:"id"`
	Spec           Spec       `json:"spec"`
	Status         Status     `json:"status"`
	Reason         string     `json:"reason,omitempty"`
	Cycles         int        `json:"cycles"`
	Failures       int        `json:"consecutive_failures"`
	TokensUsed     int64      `json:"tokens_used"`
	TokensReserved int64      `json:"tokens_reserved"`
	CostUSD        float64    `json:"cost_usd"`
	CostReserved   float64    `json:"cost_reserved_usd"`
	UsageUnknown   bool       `json:"usage_unknown"`
	Generation     int64      `json:"generation"`
	CreatedAt      time.Time  `json:"created_at"`
	StartedAt      *time.Time `json:"started_at,omitempty"`
	EndedAt        *time.Time `json:"ended_at,omitempty"`
}

// Event records one cycle, provider call or lifecycle change.
type Event struct {
	Seq       int64     `json:"seq"`
	Kind      string    `json:"kind"` // lifecycle | cycle | cycle_error | usage
	Cycle     int       `json:"cycle,omitempty"`
	Trigger   string    `json:"trigger,omitempty"`
	Tools     []string  `json:"tools,omitempty"`
	Text      string    `json:"text,omitempty"`
	Model     string    `json:"model,omitempty"`
	Duration  int64     `json:"duration_ms,omitempty"`
	Tokens    int64     `json:"tokens,omitempty"`
	CreatedAt time.Time `json:"created_at"`
}

// Runner is the agent interface used for cycles.
type Runner interface {
	Run(ctx context.Context, messages []agent.Message) (*agent.Response, error)
}

type runHandle struct {
	cancel context.CancelFunc
	done   chan struct{}
	gen    int64
}

// Manager owns experiment state and the running loops.
type Manager struct {
	db          *sql.DB
	runner      Runner
	venues      func(string) bool
	maxRunning  int
	now         func() time.Time
	mu          sync.Mutex
	runs        map[string]*runHandle
	shutdown    bool
	minInterval time.Duration
	joinTimeout time.Duration
	// unit scales Spec.IntervalS and MaxMinutes (seconds/minutes in
	// production; tests shrink it).
	unit time.Duration
	// prices and checkEvery drive event triggers.
	prices     PriceFunc
	checkEvery time.Duration
	pricing    PricingFunc
	// externalTools are exact MCP tool names the operator approved for runs.
	externalTools []string
}

// SetExternalTools approves exact external MCP tool names for experiment
// runs; others are denied by the tool layer.
func (m *Manager) SetExternalTools(names []string) { m.externalTools = append([]string(nil), names...) }

// authorizeRun refuses fictional execution unless this run's generation is
// still the current, running one. It is checked before every order.
func (m *Manager) authorizeRun(id string, gen int64) func(context.Context) error {
	return func(ctx context.Context) error {
		var cur int64
		var status Status
		if err := m.db.QueryRowContext(ctx, `SELECT generation, status FROM experiments WHERE id = ?`, id).Scan(&cur, &status); err != nil {
			return fmt.Errorf("%w: %v", ErrPersistence, err)
		}
		if cur != gen || status != Running {
			return errStale
		}
		return nil
	}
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
	{"experiments", "generation", `ALTER TABLE experiments ADD COLUMN generation INTEGER NOT NULL DEFAULT 0`},
	{"experiments", "tokens_reserved", `ALTER TABLE experiments ADD COLUMN tokens_reserved INTEGER NOT NULL DEFAULT 0`},
	{"experiments", "cost_reserved", `ALTER TABLE experiments ADD COLUMN cost_reserved REAL NOT NULL DEFAULT 0`},
	{"experiments", "usage_unknown", `ALTER TABLE experiments ADD COLUMN usage_unknown INTEGER NOT NULL DEFAULT 0`},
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

// NewManager creates the tables and recovers state after a restart:
//   - experiments left running become paused (new generation) and are never
//     resumed automatically;
//   - reservations left outstanding by a crash are charged in full, because
//     the provider may have billed those requests.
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
		now: func() time.Time { return time.Now().UTC() }, runs: map[string]*runHandle{}, minInterval: MinInterval,
		joinTimeout: defaultJoinTimeout, unit: time.Second, checkEvery: 5 * time.Second}
	if err := m.recover(); err != nil {
		return nil, fmt.Errorf("experiment recovery: %w", err)
	}
	return m, nil
}

func (m *Manager) recover() error {
	tx, err := m.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	ts := m.now().Format(time.RFC3339Nano)
	rows, err := tx.Query(`SELECT id, status, tokens_reserved, cost_reserved FROM experiments WHERE status = ? OR tokens_reserved != 0 OR cost_reserved != 0`, Running)
	if err != nil {
		return err
	}
	type pending struct {
		id     string
		status Status
		tokens int64
		cost   float64
	}
	var list []pending
	for rows.Next() {
		var p pending
		if err := rows.Scan(&p.id, &p.status, &p.tokens, &p.cost); err != nil {
			rows.Close()
			return err
		}
		list = append(list, p)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	for _, p := range list {
		if p.tokens != 0 || p.cost != 0 {
			if _, err := tx.Exec(`UPDATE experiments SET tokens_used = tokens_used + tokens_reserved, cost_usd = cost_usd + cost_reserved,
				tokens_reserved = 0, cost_reserved = 0 WHERE id = ?`, p.id); err != nil {
				return err
			}
			if err := insertEvent(tx, p.id, Event{Kind: "usage", Tokens: p.tokens,
				Text: fmt.Sprintf("charged %d reserved tokens ($%.6f) left outstanding by an interrupted run; outcome unknown", p.tokens, p.cost)}, ts); err != nil {
				return err
			}
		}
		if p.status == Running {
			if _, err := tx.Exec(`UPDATE experiments SET status = ?, reason = ?, generation = generation + 1 WHERE id = ?`,
				Paused, "server restarted; resume explicitly", p.id); err != nil {
				return err
			}
			if err := insertEvent(tx, p.id, Event{Kind: "lifecycle", Text: "paused after server restart"}, ts); err != nil {
				return err
			}
		}
	}
	return tx.Commit()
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
	for _, s := range spec.Symbols {
		if strings.TrimSpace(s) == "" || len(s) > 40 {
			return Experiment{}, fmt.Errorf("%w: invalid symbol %q", ErrInvalid, s)
		}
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
	if !(spec.MaxCostUSD >= 0) || spec.MaxCostUSD > 10_000 {
		return Experiment{}, fmt.Errorf("%w: max_cost_usd must be between 0 (no cap) and 10000", ErrInvalid)
	}
	if spec.MaxCostUSD > 0 {
		if _, err := m.currentPrices(); err != nil {
			return Experiment{}, fmt.Errorf("%w: %v", ErrInvalid, err)
		}
	}
	if spec.TriggerMovePct != 0 && !(spec.TriggerMovePct >= 0.05 && spec.TriggerMovePct <= 50) {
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
	ts := e.CreatedAt.Format(time.RFC3339Nano)
	err = m.inTx(func(tx *sql.Tx) error {
		if _, err := tx.Exec(`INSERT INTO experiments (id, spec, status, created_at) VALUES (?, ?, ?, ?)`, e.ID, string(raw), e.Status, ts); err != nil {
			return err
		}
		return insertEvent(tx, e.ID, Event{Kind: "lifecycle", Text: "created"}, ts)
	})
	if err != nil {
		return Experiment{}, fmt.Errorf("%w: %v", ErrPersistence, err)
	}
	return e, nil
}

// currentPrices returns validated model prices, or an error when pricing is
// missing, unknown, negative or non-finite.
func (m *Manager) currentPrices() (budget.Prices, error) {
	if m.pricing == nil {
		return budget.Prices{}, fmt.Errorf("max_cost_usd needs model prices, but no pricing is configured")
	}
	in, out, known := m.pricing()
	if !known {
		return budget.Prices{}, fmt.Errorf("the model's price is unknown; set price_input_per_mtok and price_output_per_mtok for its provider")
	}
	p := budget.Prices{Input: in, Output: out}
	if err := p.Validate(); err != nil {
		return budget.Prices{}, err
	}
	return p, nil
}

const selectCols = `id, spec, status, reason, cycles, failures, tokens_used, tokens_reserved, cost_usd, cost_reserved, usage_unknown, generation, created_at, started_at, ended_at`

// Get returns one experiment.
func (m *Manager) Get(id string) (Experiment, error) {
	return m.scan(m.db.QueryRow(`SELECT `+selectCols+` FROM experiments WHERE id = ?`, id))
}

// List returns all experiments, newest first.
func (m *Manager) List() ([]Experiment, error) {
	rows, err := m.db.Query(`SELECT ` + selectCols + ` FROM experiments ORDER BY created_at DESC`)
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
	var unknown int
	if err := row.Scan(&e.ID, &spec, &e.Status, &e.Reason, &e.Cycles, &e.Failures, &e.TokensUsed, &e.TokensReserved,
		&e.CostUSD, &e.CostReserved, &unknown, &e.Generation, &created, &started, &ended); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return Experiment{}, ErrNotFound
		}
		return Experiment{}, err
	}
	if err := json.Unmarshal([]byte(spec), &e.Spec); err != nil {
		return Experiment{}, fmt.Errorf("experiment %s: corrupt spec: %w", e.ID, err)
	}
	e.UsageUnknown = unknown != 0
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

// Start (or resume) runs an experiment. Allowed from created or paused. If a
// previous worker of this experiment is still stopping, Start waits for it
// to exit (bounded) so two generations never run at once.
func (m *Manager) Start(id string) (Experiment, error) {
	m.mu.Lock()
	if m.shutdown {
		m.mu.Unlock()
		return Experiment{}, fmt.Errorf("%w: server is shutting down", ErrTransition)
	}
	if h, ok := m.runs[id]; ok {
		m.mu.Unlock()
		select {
		case <-h.done:
		case <-time.After(m.joinTimeout):
			return Experiment{}, fmt.Errorf("%w: the previous run is still stopping; retry shortly", ErrTransition)
		}
		m.mu.Lock()
		if _, still := m.runs[id]; still {
			m.mu.Unlock()
			return Experiment{}, fmt.Errorf("%w: the previous run is still stopping; retry shortly", ErrTransition)
		}
	}
	defer m.mu.Unlock()
	e, err := m.Get(id)
	if err != nil {
		return Experiment{}, err
	}
	if e.Status != Created && e.Status != Paused {
		return Experiment{}, fmt.Errorf("%w: cannot start from %s", ErrTransition, e.Status)
	}
	if len(m.runs) >= m.maxRunning {
		return Experiment{}, fmt.Errorf("%w (limit %d)", ErrCapacity, m.maxRunning)
	}
	var prices budget.Prices
	priced := false
	if p, err := m.currentPrices(); err == nil {
		prices, priced = p, true
	} else if e.Spec.MaxCostUSD > 0 {
		return Experiment{}, fmt.Errorf("%w: %v", ErrInvalid, err)
	}

	ts := m.now().Format(time.RFC3339Nano)
	var gen int64
	err = m.inTx(func(tx *sql.Tx) error {
		// Resuming acknowledges any earlier "usage unknown" block.
		res, err := tx.Exec(`UPDATE experiments SET status = ?, reason = '', usage_unknown = 0, generation = generation + 1,
			started_at = COALESCE(started_at, ?) WHERE id = ? AND status IN (?, ?)`, Running, ts, id, Created, Paused)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n != 1 {
			return fmt.Errorf("%w: state changed concurrently", ErrTransition)
		}
		if err := tx.QueryRow(`SELECT generation FROM experiments WHERE id = ?`, id).Scan(&gen); err != nil {
			return err
		}
		return insertEvent(tx, id, Event{Kind: "lifecycle", Text: fmt.Sprintf("started (generation %d)", gen)}, ts)
	})
	if err != nil {
		if errors.Is(err, ErrTransition) {
			return Experiment{}, err
		}
		return Experiment{}, fmt.Errorf("%w: %v", ErrPersistence, err)
	}
	e, err = m.Get(id)
	if err != nil {
		return Experiment{}, err
	}
	ctx, cancel := context.WithCancel(context.Background())
	h := &runHandle{cancel: cancel, done: make(chan struct{}), gen: gen}
	m.runs[id] = h
	meter := &meter{m: m, id: id, gen: gen, spec: e.Spec, prices: prices, priced: priced}
	go m.loop(ctx, h, e, meter)
	return e, nil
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
	defer m.mu.Unlock()
	from := []any{Running}
	if to == Stopped {
		from = []any{Running, Paused, Created}
	}
	ts := m.now().Format(time.RFC3339Nano)
	err := m.inTx(func(tx *sql.Tx) error {
		// Bumping the generation fences out the current worker immediately.
		q := `UPDATE experiments SET status = ?, reason = ?, generation = generation + 1, ended_at = COALESCE(?, ended_at)
			WHERE id = ? AND status IN (` + strings.TrimSuffix(strings.Repeat("?,", len(from)), ",") + `)`
		args := append([]any{to, reason, endedAt(to, ts), id}, from...)
		res, err := tx.Exec(q, args...)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n != 1 {
			if _, err := m.getTx(tx, id); errors.Is(err, ErrNotFound) {
				return ErrNotFound
			}
			return fmt.Errorf("%w: cannot %s now", ErrTransition, to)
		}
		return insertEvent(tx, id, Event{Kind: "lifecycle", Text: reason}, ts)
	})
	if err != nil {
		if errors.Is(err, ErrTransition) || errors.Is(err, ErrNotFound) {
			return Experiment{}, err
		}
		return Experiment{}, fmt.Errorf("%w: %v", ErrPersistence, err)
	}
	if h, ok := m.runs[id]; ok {
		h.cancel() // the handle stays until the worker exits (see loop)
	}
	return m.Get(id)
}

// Shutdown pauses all running experiments and waits for their workers.
func (m *Manager) Shutdown() {
	m.mu.Lock()
	m.shutdown = true
	handles := make([]*runHandle, 0, len(m.runs))
	for _, h := range m.runs {
		h.cancel()
		handles = append(handles, h)
	}
	m.mu.Unlock()
	deadline := time.After(m.joinTimeout)
	for _, h := range handles {
		select {
		case <-h.done:
		case <-deadline:
		}
	}
	ts := m.now().Format(time.RFC3339Nano)
	// If this fails, restart recovery pauses the experiments instead.
	if err := m.inTx(func(tx *sql.Tx) error {
		rows, err := tx.Query(`SELECT id FROM experiments WHERE status = ?`, Running)
		if err != nil {
			return err
		}
		var ids []string
		for rows.Next() {
			var id string
			if err := rows.Scan(&id); err != nil {
				rows.Close()
				return err
			}
			ids = append(ids, id)
		}
		rows.Close()
		for _, id := range ids {
			if _, err := tx.Exec(`UPDATE experiments SET status = ?, reason = ?, generation = generation + 1 WHERE id = ? AND status = ?`,
				Paused, "server shutdown; resume explicitly", id, Running); err != nil {
				return err
			}
			if err := insertEvent(tx, id, Event{Kind: "lifecycle", Text: "paused at server shutdown"}, ts); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		log.Printf("experiment shutdown: pausing running experiments failed: %v", err)
	}
}

func (m *Manager) loop(ctx context.Context, h *runHandle, e Experiment, mt *meter) {
	id, gen := e.ID, h.gen
	defer func() {
		m.mu.Lock()
		if cur, ok := m.runs[id]; ok && cur == h {
			delete(m.runs, id)
		}
		m.mu.Unlock()
		close(h.done)
	}()
	interval := time.Duration(e.Spec.IntervalS) * m.unit
	deadline := e.StartedAt.Add(time.Duration(e.Spec.MaxMinutes) * 60 * m.unit)
	trigger := "start"
	for {
		cur, err := m.Get(id)
		if err != nil {
			m.failClosed(id, gen, fmt.Errorf("read state: %w", err))
			return
		}
		if cur.Generation != gen || cur.Status != Running {
			return
		}
		if stop, reason := limitReached(cur, deadline, m.now()); stop != "" {
			m.finish(id, gen, stop, reason)
			return
		}
		res := m.cycle(ctx, cur, gen, trigger, mt)
		switch {
		case errors.Is(res, errStale) || ctx.Err() != nil:
			return
		case errors.Is(res, ErrPersistence):
			m.failClosed(id, gen, res)
			return
		case errors.Is(res, budget.ErrExhausted):
			m.finish(id, gen, Completed, "budget would be exceeded by the next provider request; request not sent")
			return
		case errors.Is(res, budget.ErrUndeterminable):
			m.finish(id, gen, Paused, "provider spending could not be determined; the budget cannot be enforced, so the experiment was paused")
			return
		}
		after, err := m.Get(id)
		if err != nil {
			m.failClosed(id, gen, fmt.Errorf("read state: %w", err))
			return
		}
		if after.Generation != gen {
			return
		}
		if after.UsageUnknown {
			m.finish(id, gen, Paused, "provider spending could not be determined; the budget cannot be enforced, so the experiment was paused")
			return
		}
		if after.Failures >= MaxConsecutiveFailures {
			m.finish(id, gen, Failed, fmt.Sprintf("%d consecutive cycle failures", after.Failures))
			return
		}
		var ok bool
		if trigger, ok = m.wait(ctx, after, interval); !ok {
			return
		}
	}
}

// limitReached reports a terminal status when a pre-cycle limit is hit.
func limitReached(e Experiment, deadline, now time.Time) (Status, string) {
	switch {
	case e.Cycles >= e.Spec.MaxCycles:
		return Completed, fmt.Sprintf("reached max_cycles %d", e.Spec.MaxCycles)
	case !now.Before(deadline):
		return Completed, fmt.Sprintf("reached max_minutes %d", e.Spec.MaxMinutes)
	case e.UsageUnknown:
		return Paused, "provider spending could not be determined; the budget cannot be enforced, so the experiment was paused"
	case e.TokensUsed+e.TokensReserved >= int64(e.Spec.MaxTokens):
		return Completed, fmt.Sprintf("token budget exhausted: used %d of %d", e.TokensUsed, e.Spec.MaxTokens)
	case e.Spec.MaxCostUSD > 0 && e.CostUSD+e.CostReserved >= e.Spec.MaxCostUSD:
		return Completed, fmt.Sprintf("cost budget exhausted: spent $%.6f of $%.2f", e.CostUSD, e.Spec.MaxCostUSD)
	}
	return "", ""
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

// finish ends a run from inside its loop, fenced by generation: if an
// operator already halted or restarted the experiment, nothing is written.
func (m *Manager) finish(id string, gen int64, to Status, reason string) {
	ts := m.now().Format(time.RFC3339Nano)
	err := m.inTx(func(tx *sql.Tx) error {
		res, err := tx.Exec(`UPDATE experiments SET status = ?, reason = ?, ended_at = COALESCE(?, ended_at) WHERE id = ? AND generation = ?`,
			to, reason, endedAt(to, ts), id, gen)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n != 1 {
			return errStale
		}
		return insertEvent(tx, id, Event{Kind: "lifecycle", Text: reason}, ts)
	})
	if err != nil && !errors.Is(err, errStale) {
		m.failClosed(id, gen, err)
	}
}

// failClosed marks the run failed after a persistence error. If even that
// write fails the run has already stopped (the loop returns) and no further
// provider requests are made; the state is reconciled at the next start.
func (m *Manager) failClosed(id string, gen int64, cause error) {
	ts := m.now().Format(time.RFC3339Nano)
	m.db.Exec(`UPDATE experiments SET status = ?, reason = ?, ended_at = COALESCE(ended_at, ?) WHERE id = ? AND generation = ?`,
		Failed, truncate("persistence failure, run stopped: "+cause.Error()), ts, id, gen)
}

// cycle runs one bounded agent turn under the run's scope and budget meter,
// then commits the cycle result and its event atomically, fenced by the
// generation. It returns errStale, a budget error, an ErrPersistence error,
// or nil.
func (m *Manager) cycle(ctx context.Context, e Experiment, gen int64, trigger string, mt *meter) error {
	n := e.Cycles + 1
	persona, err := prompts.Resolve(e.Spec.Persona)
	if err != nil || (e.Spec.PersonaVersion != "" && persona.Version != e.Spec.PersonaVersion) {
		// The reviewed prompt changed after the experiment was created. An
		// experiment must not silently switch prompt versions mid-run.
		return m.commitCycle(e.ID, gen, false, Event{Kind: "cycle_error", Cycle: n, Trigger: trigger, Text: fmt.Sprintf(
			"persona %q version %s is no longer available; create a successor experiment", e.Spec.Persona, e.Spec.PersonaVersion)})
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
	cctx = agent.WithScope(cctx, agent.Scope{ExperimentID: e.ID, Venue: e.Spec.Venue, Symbols: e.Spec.Symbols,
		ExternalTools: m.externalTools, Authorize: m.authorizeRun(e.ID, gen)})
	cctx = budget.WithMeter(cctx, mt)
	start := m.now()
	resp, err := m.runner.Run(cctx, []agent.Message{{Role: "user", Content: prompt}})
	dur := m.now().Sub(start).Milliseconds()
	if mt.persistErr() != nil {
		return fmt.Errorf("%w: %v", ErrPersistence, mt.persistErr())
	}
	if ctx.Err() != nil {
		return errStale // cancelled by pause/stop/shutdown; nothing more to record for this generation
	}
	if err != nil {
		cerr := m.commitCycle(e.ID, gen, false, Event{Kind: "cycle_error", Cycle: n, Trigger: trigger, Text: err.Error(), Duration: dur})
		if cerr != nil {
			return cerr
		}
		if errors.Is(err, budget.ErrExhausted) || errors.Is(err, budget.ErrUndeterminable) {
			return err
		}
		return nil
	}
	var tools []string
	for _, t := range resp.ToolsUsed {
		tools = append(tools, t.Name)
	}
	var tokens int64
	if resp.Usage != nil {
		tokens = int64(resp.Usage.InputTokens + resp.Usage.OutputTokens)
	}
	return m.commitCycle(e.ID, gen, true, Event{Kind: "cycle", Cycle: n, Trigger: trigger, Tools: tools, Text: resp.Content,
		Model: resp.Model, Duration: dur, Tokens: tokens})
}

// commitCycle records a finished cycle and its event in one transaction,
// fenced by generation.
func (m *Manager) commitCycle(id string, gen int64, ok bool, ev Event) error {
	ts := m.now().Format(time.RFC3339Nano)
	err := m.inTx(func(tx *sql.Tx) error {
		q := `UPDATE experiments SET cycles = cycles + 1, failures = failures + 1 WHERE id = ? AND generation = ?`
		if ok {
			q = `UPDATE experiments SET cycles = cycles + 1, failures = 0 WHERE id = ? AND generation = ?`
		}
		res, err := tx.Exec(q, id, gen)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n != 1 {
			return errStale
		}
		return insertEvent(tx, id, ev, ts)
	})
	switch {
	case err == nil:
		return nil
	case errors.Is(err, errStale):
		return errStale
	default:
		return fmt.Errorf("%w: %v", ErrPersistence, err)
	}
}

func (m *Manager) getTx(tx *sql.Tx, id string) (Experiment, error) {
	return m.scan(tx.QueryRow(`SELECT `+selectCols+` FROM experiments WHERE id = ?`, id))
}

func (m *Manager) inTx(fn func(*sql.Tx) error) error {
	tx, err := m.db.Begin()
	if err != nil {
		return err
	}
	if err := fn(tx); err != nil {
		tx.Rollback()
		return err
	}
	return tx.Commit()
}

func endedAt(s Status, ts string) any {
	if s == Stopped || s == Completed || s == Failed {
		return ts
	}
	return nil
}

func truncate(s string) string {
	if len(s) > maxEventText {
		return s[:maxEventText] + "..."
	}
	return s
}

func insertEvent(tx *sql.Tx, id string, ev Event, ts string) error {
	ev.Text = truncate(ev.Text)
	tools, _ := json.Marshal(ev.Tools)
	if ev.Tools == nil {
		tools = []byte("[]")
	}
	_, err := tx.Exec(`INSERT INTO experiment_events (experiment_id, kind, cycle, trigger, tools, text, model, duration_ms, tokens, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`, id, ev.Kind, ev.Cycle, ev.Trigger, string(tools), ev.Text, ev.Model, ev.Duration, ev.Tokens, ts)
	return err
}
