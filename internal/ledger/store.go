package ledger

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"math/big"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
)

var (
	ErrInsufficientFunds = errors.New("ledger: insufficient funds")
	ErrInsufficientHold  = errors.New("ledger: insufficient holdings")
	ErrAccountNotFound   = errors.New("ledger: account not found")
	ErrAccountArchived   = errors.New("ledger: account archived")
	ErrInvalid           = errors.New("ledger: invalid request")
	ErrReconcile         = errors.New("ledger: reconciliation mismatch")
	// ErrIdempotencyConflict means a client order ID was reused for a
	// different order.
	ErrIdempotencyConflict = errors.New("ledger: client order id reused for a different order")
)

// migrations are applied in order and recorded in schema_migrations. Never
// edit an applied migration; append a new one.
var migrations = []struct {
	version int
	name    string
	stmts   []string
}{
	{1, "virtual ledger", []string{
		`CREATE TABLE virtual_accounts (
			id TEXT PRIMARY KEY,
			name TEXT NOT NULL UNIQUE,
			quote_asset TEXT NOT NULL,
			fee_rate INTEGER NOT NULL,
			created_at TEXT NOT NULL,
			archived_at TEXT
		)`,
		`CREATE TABLE virtual_balances (
			account_id TEXT NOT NULL REFERENCES virtual_accounts(id),
			asset TEXT NOT NULL,
			amount INTEGER NOT NULL,
			cost INTEGER NOT NULL DEFAULT 0,
			PRIMARY KEY (account_id, asset)
		)`,
		`CREATE TABLE virtual_ledger (
			seq INTEGER PRIMARY KEY AUTOINCREMENT,
			account_id TEXT NOT NULL REFERENCES virtual_accounts(id),
			asset TEXT NOT NULL,
			delta INTEGER NOT NULL,
			kind TEXT NOT NULL,
			order_id TEXT,
			created_at TEXT NOT NULL
		)`,
		`CREATE INDEX idx_virtual_ledger_account ON virtual_ledger(account_id, seq)`,
		`CREATE TABLE virtual_orders (
			id TEXT PRIMARY KEY,
			account_id TEXT NOT NULL REFERENCES virtual_accounts(id),
			client_order_id TEXT,
			symbol TEXT NOT NULL,
			side TEXT NOT NULL,
			type TEXT NOT NULL,
			quantity INTEGER NOT NULL,
			price INTEGER NOT NULL,
			fee INTEGER NOT NULL,
			status TEXT NOT NULL,
			quote_time TEXT NOT NULL,
			created_at TEXT NOT NULL,
			UNIQUE (account_id, client_order_id)
		)`,
	}},
	// realized is the fill's realized PnL in the quote asset, net of its fee
	// (a buy realizes -fee). Fills recorded before v2 read as 0.
	{2, "realized pnl per fill", []string{
		`ALTER TABLE virtual_orders ADD COLUMN realized INTEGER NOT NULL DEFAULT 0`,
		`CREATE INDEX idx_virtual_orders_day ON virtual_orders(account_id, created_at)`,
	}},
}

// Migrate applies pending ledger migrations transactionally.
func Migrate(db *sql.DB) error {
	if _, err := db.Exec(`CREATE TABLE IF NOT EXISTS schema_migrations (
		version INTEGER PRIMARY KEY, name TEXT NOT NULL, applied_at TEXT NOT NULL)`); err != nil {
		return fmt.Errorf("ledger migrate: %w", err)
	}
	for _, m := range migrations {
		var n int
		if err := db.QueryRow(`SELECT COUNT(*) FROM schema_migrations WHERE version = ?`, m.version).Scan(&n); err != nil {
			return fmt.Errorf("ledger migrate: %w", err)
		}
		if n > 0 {
			continue
		}
		tx, err := db.Begin()
		if err != nil {
			return fmt.Errorf("ledger migrate: %w", err)
		}
		for _, stmt := range m.stmts {
			if _, err := tx.Exec(stmt); err != nil {
				tx.Rollback()
				return fmt.Errorf("ledger migrate v%d: %w", m.version, err)
			}
		}
		if _, err := tx.Exec(`INSERT INTO schema_migrations (version, name, applied_at) VALUES (?, ?, ?)`,
			m.version, m.name, time.Now().UTC().Format(time.RFC3339Nano)); err != nil {
			tx.Rollback()
			return fmt.Errorf("ledger migrate v%d: %w", m.version, err)
		}
		if err := tx.Commit(); err != nil {
			return fmt.Errorf("ledger migrate v%d: %w", m.version, err)
		}
	}
	return nil
}

// Account is a fictional ATUM-owned account.
type Account struct {
	ID         string
	Name       string
	QuoteAsset string
	FeeRate    Units
	CreatedAt  time.Time
	Archived   bool
}

// Balance is an account's holding of one asset. For instruments, Cost is the
// remaining cost basis in the quote asset.
type Balance struct {
	Asset  string
	Amount Units
	Cost   Units
}

// Side of a fill.
type Side string

const (
	Buy  Side = "BUY"
	Sell Side = "SELL"
)

// FillRequest asks the ledger to record a market fill at a known price.
type FillRequest struct {
	AccountID     string
	ClientOrderID string // idempotency key; a repeat returns the original fill
	Symbol        string
	Side          Side
	Quantity      Units
	Price         Units
	QuoteTime     time.Time
}

// Order is a recorded, filled virtual order.
type Order struct {
	ID            string
	AccountID     string
	ClientOrderID string
	Symbol        string
	Side          Side
	Quantity      Units
	Price         Units
	Fee           Units
	QuoteTime     time.Time
	CreatedAt     time.Time
}

// Store persists virtual accounts. All writes are serialized and each
// mutation is one transaction.
type Store struct {
	db  *sql.DB
	mu  sync.Mutex
	now func() time.Time
}

// NewStore migrates the schema and returns a store.
func NewStore(db *sql.DB) (*Store, error) {
	if err := Migrate(db); err != nil {
		return nil, err
	}
	return &Store{db: db, now: func() time.Time { return time.Now().UTC() }}, nil
}

// CreateAccount creates an account funded with initial capital, recorded as
// an initial_capital ledger entry.
func (s *Store) CreateAccount(ctx context.Context, name, quoteAsset string, initial, feeRate Units) (Account, error) {
	name, quoteAsset = strings.TrimSpace(name), strings.ToUpper(strings.TrimSpace(quoteAsset))
	if name == "" || quoteAsset == "" || initial < 0 || feeRate < 0 || feeRate >= unit {
		return Account{}, fmt.Errorf("%w: name, quote asset, non-negative capital and fee rate in [0,1) are required", ErrInvalid)
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	acct := Account{ID: uuid.NewString(), Name: name, QuoteAsset: quoteAsset, FeeRate: feeRate, CreatedAt: s.now()}
	ts := acct.CreatedAt.Format(time.RFC3339Nano)
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Account{}, err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `INSERT INTO virtual_accounts (id, name, quote_asset, fee_rate, created_at) VALUES (?, ?, ?, ?, ?)`,
		acct.ID, acct.Name, acct.QuoteAsset, int64(feeRate), ts); err != nil {
		return Account{}, fmt.Errorf("create account: %w", err)
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO virtual_balances (account_id, asset, amount) VALUES (?, ?, ?)`,
		acct.ID, quoteAsset, int64(initial)); err != nil {
		return Account{}, err
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO virtual_ledger (account_id, asset, delta, kind, created_at) VALUES (?, ?, ?, 'initial_capital', ?)`,
		acct.ID, quoteAsset, int64(initial), ts); err != nil {
		return Account{}, err
	}
	return acct, tx.Commit()
}

// AccountByName returns the account with the given name.
func (s *Store) AccountByName(ctx context.Context, name string) (Account, error) {
	return s.scanAccount(s.db.QueryRowContext(ctx,
		`SELECT id, name, quote_asset, fee_rate, created_at, archived_at FROM virtual_accounts WHERE name = ?`, name))
}

// Account returns the account with the given ID.
func (s *Store) Account(ctx context.Context, id string) (Account, error) {
	return s.scanAccount(s.db.QueryRowContext(ctx,
		`SELECT id, name, quote_asset, fee_rate, created_at, archived_at FROM virtual_accounts WHERE id = ?`, id))
}

func (s *Store) scanAccount(row *sql.Row) (Account, error) {
	var a Account
	var fee int64
	var created string
	var archived sql.NullString
	if err := row.Scan(&a.ID, &a.Name, &a.QuoteAsset, &fee, &created, &archived); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return Account{}, ErrAccountNotFound
		}
		return Account{}, err
	}
	a.FeeRate = Units(fee)
	a.CreatedAt, _ = time.Parse(time.RFC3339Nano, created)
	a.Archived = archived.Valid
	return a, nil
}

// Accounts lists all accounts, oldest first.
func (s *Store) Accounts(ctx context.Context) ([]Account, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id FROM virtual_accounts ORDER BY created_at, id`)
	if err != nil {
		return nil, err
	}
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return nil, err
		}
		ids = append(ids, id)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	out := make([]Account, 0, len(ids))
	for _, id := range ids {
		a, err := s.Account(ctx, id)
		if err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, nil
}

// Balances returns every non-empty holding of the account, quote asset first.
func (s *Store) Balances(ctx context.Context, accountID string) ([]Balance, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT b.asset, b.amount, b.cost FROM virtual_balances b
		JOIN virtual_accounts a ON a.id = b.account_id
		WHERE b.account_id = ? AND (b.amount != 0 OR b.asset = a.quote_asset)
		ORDER BY b.asset = a.quote_asset DESC, b.asset`, accountID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Balance
	for rows.Next() {
		var b Balance
		var amount, cost int64
		if err := rows.Scan(&b.Asset, &amount, &cost); err != nil {
			return nil, err
		}
		b.Amount, b.Cost = Units(amount), Units(cost)
		out = append(out, b)
	}
	return out, rows.Err()
}

// Fill records a market fill atomically: order row, ledger entries and
// balance updates commit together or not at all. Repeating a ClientOrderID
// returns the original order with duplicate=true and changes nothing.
func (s *Store) Fill(ctx context.Context, req FillRequest) (order Order, duplicate bool, err error) {
	if req.Quantity <= 0 || req.Price <= 0 || req.QuoteTime.IsZero() || strings.TrimSpace(req.Symbol) == "" ||
		(req.Side != Buy && req.Side != Sell) {
		return Order{}, false, fmt.Errorf("%w: symbol, side, positive quantity and price, and quote time are required", ErrInvalid)
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Order{}, false, err
	}
	defer tx.Rollback()

	acct, err := s.scanAccount(tx.QueryRowContext(ctx,
		`SELECT id, name, quote_asset, fee_rate, created_at, archived_at FROM virtual_accounts WHERE id = ?`, req.AccountID))
	if err != nil {
		return Order{}, false, err
	}
	if acct.Archived {
		return Order{}, false, ErrAccountArchived
	}
	if base, quote, ok := strings.Cut(req.Symbol, "/"); ok && (base == "" || !strings.EqualFold(quote, acct.QuoteAsset)) {
		return Order{}, false, fmt.Errorf("%w: %s is not priced in the account's quote asset %s", ErrInvalid, req.Symbol, acct.QuoteAsset)
	}
	if strings.EqualFold(req.Symbol, acct.QuoteAsset) {
		return Order{}, false, fmt.Errorf("%w: cannot trade the quote asset itself", ErrInvalid)
	}

	if req.ClientOrderID != "" {
		existing, err := scanOrder(tx.QueryRowContext(ctx, orderSelect+` WHERE account_id = ? AND client_order_id = ?`,
			acct.ID, req.ClientOrderID))
		if err == nil {
			if existing.Symbol != req.Symbol || existing.Side != req.Side || existing.Quantity != req.Quantity {
				return Order{}, false, fmt.Errorf("%w: %q was %s %s %s", ErrIdempotencyConflict, req.ClientOrderID,
					existing.Side, existing.Quantity, existing.Symbol)
			}
			return existing, true, nil
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return Order{}, false, err
		}
	}

	cash, _, err := balanceTx(ctx, tx, acct.ID, acct.QuoteAsset)
	if err != nil {
		return Order{}, false, err
	}
	held, cost, err := balanceTx(ctx, tx, acct.ID, req.Symbol)
	if err != nil {
		return Order{}, false, err
	}

	var cashDelta, feeDelta, holdDelta, costDelta, realized Units
	var fee Units
	if req.Side == Buy {
		notional, err := Mul(req.Quantity, req.Price, RoundUp)
		if err != nil {
			return Order{}, false, err
		}
		if fee, err = Mul(notional, acct.FeeRate, RoundUp); err != nil {
			return Order{}, false, err
		}
		total, err := Add(notional, fee)
		if err != nil {
			return Order{}, false, err
		}
		if cash < total {
			return Order{}, false, fmt.Errorf("%w: need %s %s, have %s", ErrInsufficientFunds, total, acct.QuoteAsset, cash)
		}
		cashDelta, feeDelta, holdDelta, costDelta = -notional, -fee, req.Quantity, notional
		realized = -fee
	} else {
		if held < req.Quantity {
			return Order{}, false, fmt.Errorf("%w: hold %s %s, sell %s", ErrInsufficientHold, held, req.Symbol, req.Quantity)
		}
		notional, err := Mul(req.Quantity, req.Price, RoundDown)
		if err != nil {
			return Order{}, false, err
		}
		if fee, err = Mul(notional, acct.FeeRate, RoundUp); err != nil {
			return Order{}, false, err
		}
		// Remove the sold share of cost basis; a full sell removes all of it.
		released := cost
		if req.Quantity < held {
			r := new(big.Int).Mul(big.NewInt(int64(cost)), big.NewInt(int64(req.Quantity)))
			released = Units(r.Quo(r, big.NewInt(int64(held))).Int64())
		}
		cashDelta, feeDelta, holdDelta, costDelta = notional, -fee, -req.Quantity, -released
		realized = notional - released - fee
	}

	order = Order{
		ID: uuid.NewString(), AccountID: acct.ID, ClientOrderID: req.ClientOrderID, Symbol: req.Symbol,
		Side: req.Side, Quantity: req.Quantity, Price: req.Price, Fee: fee,
		QuoteTime: req.QuoteTime.UTC(), CreatedAt: s.now(),
	}
	ts := order.CreatedAt.Format(time.RFC3339Nano)
	var clientID any
	if order.ClientOrderID != "" {
		clientID = order.ClientOrderID
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO virtual_orders
		(id, account_id, client_order_id, symbol, side, type, quantity, price, fee, status, quote_time, created_at, realized)
		VALUES (?, ?, ?, ?, ?, 'MARKET', ?, ?, ?, 'FILLED', ?, ?, ?)`,
		order.ID, acct.ID, clientID, order.Symbol, string(order.Side), int64(order.Quantity), int64(order.Price),
		int64(order.Fee), order.QuoteTime.Format(time.RFC3339Nano), ts, int64(realized)); err != nil {
		return Order{}, false, fmt.Errorf("record order: %w", err)
	}

	entries := []struct {
		asset string
		delta Units
		kind  string
	}{
		{acct.QuoteAsset, cashDelta, "trade"},
		{acct.QuoteAsset, feeDelta, "fee"},
		{req.Symbol, holdDelta, "trade"},
	}
	for _, e := range entries {
		if e.delta == 0 {
			continue
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO virtual_ledger (account_id, asset, delta, kind, order_id, created_at)
			VALUES (?, ?, ?, ?, ?, ?)`, acct.ID, e.asset, int64(e.delta), e.kind, order.ID, ts); err != nil {
			return Order{}, false, err
		}
	}
	if _, err := tx.ExecContext(ctx, `UPDATE virtual_balances SET amount = amount + ? WHERE account_id = ? AND asset = ?`,
		int64(cashDelta+feeDelta), acct.ID, acct.QuoteAsset); err != nil {
		return Order{}, false, err
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO virtual_balances (account_id, asset, amount, cost) VALUES (?, ?, ?, ?)
		ON CONFLICT (account_id, asset) DO UPDATE SET amount = amount + excluded.amount, cost = cost + excluded.cost`,
		acct.ID, req.Symbol, int64(holdDelta), int64(costDelta)); err != nil {
		return Order{}, false, err
	}
	if err := tx.Commit(); err != nil {
		return Order{}, false, err
	}
	return order, false, nil
}

// RealizedOnDay returns the account's realized PnL net of fees for fills on
// the UTC calendar day containing day.
func (s *Store) RealizedOnDay(ctx context.Context, accountID string, day time.Time) (Units, error) {
	start := day.UTC().Format("2006-01-02")
	end := day.UTC().AddDate(0, 0, 1).Format("2006-01-02")
	var sum sql.NullInt64
	// created_at is RFC 3339 UTC, so a date prefix compares correctly.
	if err := s.db.QueryRowContext(ctx, `SELECT SUM(realized) FROM virtual_orders WHERE account_id = ? AND created_at >= ? AND created_at < ?`,
		accountID, start, end).Scan(&sum); err != nil {
		return 0, err
	}
	return Units(sum.Int64), nil
}

// OrderByClientID returns the account's order with this client order ID.
func (s *Store) OrderByClientID(ctx context.Context, accountID, clientID string) (Order, bool, error) {
	o, err := scanOrder(s.db.QueryRowContext(ctx, orderSelect+` WHERE account_id = ? AND client_order_id = ?`, accountID, clientID))
	if errors.Is(err, sql.ErrNoRows) {
		return Order{}, false, nil
	}
	if err != nil {
		return Order{}, false, err
	}
	return o, true, nil
}

func balanceTx(ctx context.Context, tx *sql.Tx, accountID, asset string) (amount, cost Units, err error) {
	var a, c int64
	err = tx.QueryRowContext(ctx, `SELECT amount, cost FROM virtual_balances WHERE account_id = ? AND asset = ?`,
		accountID, asset).Scan(&a, &c)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, 0, nil
	}
	return Units(a), Units(c), err
}

const orderSelect = `SELECT id, account_id, COALESCE(client_order_id, ''), symbol, side, quantity, price, fee, quote_time, created_at FROM virtual_orders`

func scanOrder(row interface{ Scan(...any) error }) (Order, error) {
	var o Order
	var side, qt, created string
	var qty, price, fee int64
	if err := row.Scan(&o.ID, &o.AccountID, &o.ClientOrderID, &o.Symbol, &side, &qty, &price, &fee, &qt, &created); err != nil {
		return Order{}, err
	}
	o.Side, o.Quantity, o.Price, o.Fee = Side(side), Units(qty), Units(price), Units(fee)
	o.QuoteTime, _ = time.Parse(time.RFC3339Nano, qt)
	o.CreatedAt, _ = time.Parse(time.RFC3339Nano, created)
	return o, nil
}

// Orders returns the account's orders, oldest first.
func (s *Store) Orders(ctx context.Context, accountID string) ([]Order, error) {
	rows, err := s.db.QueryContext(ctx, orderSelect+` WHERE account_id = ? ORDER BY created_at, id`, accountID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Order
	for rows.Next() {
		o, err := scanOrder(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, o)
	}
	return out, rows.Err()
}

// Reconcile verifies that each balance equals the sum of its ledger entries
// and that no balance is negative.
func (s *Store) Reconcile(ctx context.Context, accountID string) error {
	rows, err := s.db.QueryContext(ctx, `SELECT b.asset, b.amount, COALESCE(SUM(l.delta), 0)
		FROM virtual_balances b LEFT JOIN virtual_ledger l ON l.account_id = b.account_id AND l.asset = b.asset
		WHERE b.account_id = ? GROUP BY b.asset, b.amount`, accountID)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var asset string
		var amount, sum int64
		if err := rows.Scan(&asset, &amount, &sum); err != nil {
			return err
		}
		if amount != sum || amount < 0 {
			return fmt.Errorf("%w: %s balance %s, ledger sum %s", ErrReconcile, asset, Units(amount), Units(sum))
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	var orphan int
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM virtual_ledger l WHERE l.account_id = ? AND NOT EXISTS
		(SELECT 1 FROM virtual_balances b WHERE b.account_id = l.account_id AND b.asset = l.asset)`, accountID).Scan(&orphan); err != nil {
		return err
	}
	if orphan > 0 {
		return fmt.Errorf("%w: %d ledger entries without a balance", ErrReconcile, orphan)
	}
	return nil
}
