package ledger

import (
	"context"
	"database/sql"
	"errors"
	"math"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Lord1Egypt/atum/internal/adapter"
	"github.com/Lord1Egypt/atum/internal/database"
	"github.com/Lord1Egypt/atum/internal/execution"
	"github.com/Lord1Egypt/atum/internal/risk"
)

func u(t *testing.T, s string) Units {
	t.Helper()
	v, err := ParseUnits(s)
	if err != nil {
		t.Fatal(err)
	}
	return v
}

func TestUnitsParseAndFormat(t *testing.T) {
	for in, want := range map[string]string{
		"0": "0", "1": "1", "1.5": "1.5", "-2.25": "-2.25", "0.00000001": "0.00000001",
		"67000.12345678": "67000.12345678", ".5": "0.5", "10.10": "10.1",
	} {
		v, err := ParseUnits(in)
		if err != nil {
			t.Fatalf("%s: %v", in, err)
		}
		if v.String() != want {
			t.Errorf("%s -> %s, want %s", in, v, want)
		}
	}
	for _, bad := range []string{"", "1.123456789", "abc", "1e5", "1..2", "--1", "92233720369"} {
		if _, err := ParseUnits(bad); err == nil {
			t.Errorf("%q should be rejected", bad)
		}
	}
	if _, err := FromFloat(math.NaN()); err == nil {
		t.Error("NaN must be rejected")
	}
	if v, _ := FromFloat(0.1); v != 10_000_000 {
		t.Errorf("FromFloat(0.1) = %d", v)
	}
}

func TestMulRoundingNeverCreatesMoney(t *testing.T) {
	a, b := u(t, "0.00000001"), u(t, "0.5")
	if got, _ := Mul(a, b, RoundUp); got != 1 {
		t.Errorf("round up: %d", got)
	}
	if got, _ := Mul(a, b, RoundDown); got != 0 {
		t.Errorf("round down: %d", got)
	}
	if got, _ := Mul(u(t, "3"), u(t, "1.1"), RoundDown); got.String() != "3.3" {
		t.Errorf("exact product: %s", got)
	}
	if _, err := Mul(u(t, "90000000000"), u(t, "90000000000"), RoundDown); !errors.Is(err, ErrPrecision) {
		t.Errorf("overflow: %v", err)
	}
}

func openStore(t *testing.T, path string) (*Store, *sql.DB) {
	t.Helper()
	db, err := database.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	s, err := NewStore(db)
	if err != nil {
		t.Fatal(err)
	}
	return s, db
}

func newAccount(t *testing.T, s *Store, name, capital, fee string) Account {
	t.Helper()
	a, err := s.CreateAccount(context.Background(), name, "USDT", u(t, capital), u(t, fee))
	if err != nil {
		t.Fatal(err)
	}
	return a
}

func cash(t *testing.T, s *Store, id string) Units {
	t.Helper()
	bals, err := s.Balances(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	for _, b := range bals {
		if b.Asset == "USDT" {
			return b.Amount
		}
	}
	return 0
}

func fill(s *Store, id, client string, side Side, qty, price Units) (Order, bool, error) {
	return s.Fill(context.Background(), FillRequest{AccountID: id, ClientOrderID: client, Symbol: "BTC/USDT",
		Side: side, Quantity: qty, Price: price, QuoteTime: time.Now()})
}

func TestFillBuySellFeesAndCostBasis(t *testing.T) {
	s, _ := openStore(t, filepath.Join(t.TempDir(), "a.db"))
	a := newAccount(t, s, "paper", "10000", "0.001")

	if _, _, err := fill(s, a.ID, "", Buy, u(t, "0.1"), u(t, "60000")); err != nil {
		t.Fatal(err)
	}
	// 6000 notional + 6 fee.
	if got := cash(t, s, a.ID).String(); got != "3994" {
		t.Fatalf("cash after buy %s", got)
	}
	o, _, err := fill(s, a.ID, "", Sell, u(t, "0.04"), u(t, "65000"))
	if err != nil {
		t.Fatal(err)
	}
	if o.Fee.String() != "2.6" {
		t.Fatalf("sell fee %s", o.Fee)
	}
	// +2600 notional - 2.6 fee.
	if got := cash(t, s, a.ID).String(); got != "6591.4" {
		t.Fatalf("cash after sell %s", got)
	}
	bals, _ := s.Balances(context.Background(), a.ID)
	var held Balance
	for _, b := range bals {
		if b.Asset == "BTC/USDT" {
			held = b
		}
	}
	// 60% of the position remains, with 60% of the 6000 cost basis.
	if held.Amount.String() != "0.06" || held.Cost.String() != "3600" {
		t.Fatalf("holding %s cost %s", held.Amount, held.Cost)
	}
	if err := s.Reconcile(context.Background(), a.ID); err != nil {
		t.Fatal(err)
	}
}

func TestFillRejectionsLeaveStateUnchanged(t *testing.T) {
	s, _ := openStore(t, filepath.Join(t.TempDir(), "a.db"))
	a := newAccount(t, s, "paper", "100", "0.01")

	if _, _, err := fill(s, a.ID, "", Buy, u(t, "1"), u(t, "100")); !errors.Is(err, ErrInsufficientFunds) {
		t.Fatalf("fee must be covered: %v", err)
	}
	if _, _, err := fill(s, a.ID, "", Sell, u(t, "1"), u(t, "100")); !errors.Is(err, ErrInsufficientHold) {
		t.Fatalf("sell without holdings: %v", err)
	}
	_, _, err := s.Fill(context.Background(), FillRequest{AccountID: a.ID, Symbol: "ETH/BTC", Side: Buy,
		Quantity: u(t, "1"), Price: u(t, "1"), QuoteTime: time.Now()})
	if !errors.Is(err, ErrInvalid) {
		t.Fatalf("foreign quote asset: %v", err)
	}
	if _, _, err := fill(s, "missing", "", Buy, u(t, "1"), u(t, "1")); !errors.Is(err, ErrAccountNotFound) {
		t.Fatalf("unknown account: %v", err)
	}
	for _, bad := range []FillRequest{
		{AccountID: a.ID, Symbol: "BTC/USDT", Side: Buy, Quantity: 0, Price: 1, QuoteTime: time.Now()},
		{AccountID: a.ID, Symbol: "BTC/USDT", Side: Buy, Quantity: 1, Price: -1, QuoteTime: time.Now()},
		{AccountID: a.ID, Symbol: "BTC/USDT", Side: "HOLD", Quantity: 1, Price: 1, QuoteTime: time.Now()},
		{AccountID: a.ID, Symbol: "BTC/USDT", Side: Buy, Quantity: 1, Price: 1},
	} {
		if _, _, err := s.Fill(context.Background(), bad); !errors.Is(err, ErrInvalid) {
			t.Errorf("%+v: %v", bad, err)
		}
	}
	if got := cash(t, s, a.ID).String(); got != "100" {
		t.Fatalf("cash changed to %s", got)
	}
	if orders, _ := s.Orders(context.Background(), a.ID); len(orders) != 0 {
		t.Fatalf("rejected fills recorded orders: %+v", orders)
	}
	if err := s.Reconcile(context.Background(), a.ID); err != nil {
		t.Fatal(err)
	}
}

func TestFillIdempotentByClientOrderID(t *testing.T) {
	s, _ := openStore(t, filepath.Join(t.TempDir(), "a.db"))
	a := newAccount(t, s, "paper", "1000", "0")

	first, dup, err := fill(s, a.ID, "call-1", Buy, u(t, "1"), u(t, "100"))
	if err != nil || dup {
		t.Fatalf("first: %v dup=%v", err, dup)
	}
	again, dup, err := fill(s, a.ID, "call-1", Buy, u(t, "1"), u(t, "100"))
	if err != nil || !dup || again.ID != first.ID {
		t.Fatalf("replay: %v dup=%v id %s vs %s", err, dup, again.ID, first.ID)
	}
	if got := cash(t, s, a.ID).String(); got != "900" {
		t.Fatalf("replay filled twice: cash %s", got)
	}
	// The same client ID on another account is independent.
	b := newAccount(t, s, "other", "1000", "0")
	if _, dup, err := fill(s, b.ID, "call-1", Buy, u(t, "1"), u(t, "100")); err != nil || dup {
		t.Fatalf("other account: %v dup=%v", err, dup)
	}
}

func TestStatePersistsAcrossRestart(t *testing.T) {
	path := filepath.Join(t.TempDir(), "a.db")
	s, db := openStore(t, path)
	a := newAccount(t, s, "paper", "5000", "0.001")
	if _, _, err := fill(s, a.ID, "x", Buy, u(t, "0.5"), u(t, "1000")); err != nil {
		t.Fatal(err)
	}
	before := cash(t, s, a.ID)
	db.Close()

	s2, db2 := openStore(t, path)
	defer db2.Close()
	got, err := s2.AccountByName(context.Background(), "paper")
	if err != nil || got.ID != a.ID || got.FeeRate != a.FeeRate {
		t.Fatalf("account after restart: %+v %v", got, err)
	}
	if after := cash(t, s2, a.ID); after != before {
		t.Fatalf("cash %s after restart, was %s", after, before)
	}
	if _, dup, _ := fill(s2, a.ID, "x", Buy, u(t, "0.5"), u(t, "1000")); !dup {
		t.Fatal("idempotency key must survive restart")
	}
	if err := s2.Reconcile(context.Background(), a.ID); err != nil {
		t.Fatal(err)
	}
	if err := Migrate(db2); err != nil {
		t.Fatalf("re-running migrations must be a no-op: %v", err)
	}
}

// Conservation: at a single price with no fee, cash plus holdings valued at
// that price never exceeds initial capital, and falls short by at most one
// unit (1e-8) per fill, the rounding always charged against the account.
func TestConservationExact(t *testing.T) {
	s, _ := openStore(t, filepath.Join(t.TempDir(), "a.db"))
	a := newAccount(t, s, "paper", "10000", "0")
	price := u(t, "123.45678901")
	fills := 0
	for _, step := range []struct {
		side Side
		qty  string
	}{{Buy, "3"}, {Buy, "7.12345678"}, {Sell, "2.5"}, {Sell, "1000"}, {Buy, "100000"}, {Sell, "7.62345678"}} {
		if _, _, err := fill(s, a.ID, "", step.side, u(t, step.qty), price); err == nil {
			fills++
		}
		bals, _ := s.Balances(context.Background(), a.ID)
		var total Units
		for _, b := range bals {
			if b.Asset == "USDT" {
				total += b.Amount
			} else {
				v, _ := Mul(b.Amount, price, RoundDown)
				total += v
			}
		}
		if diff := total - u(t, "10000"); diff > 0 || diff < -Units(2*fills) {
			t.Fatalf("after %s %s: equity %s", step.side, step.qty, total)
		}
		if err := s.Reconcile(context.Background(), a.ID); err != nil {
			t.Fatal(err)
		}
	}
}

func TestConcurrentFillsNeverOverspend(t *testing.T) {
	s, _ := openStore(t, filepath.Join(t.TempDir(), "a.db"))
	a := newAccount(t, s, "paper", "1000", "0")
	var ok atomic.Int32
	var wg sync.WaitGroup
	for i := 0; i < 40; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, _, err := fill(s, a.ID, "", Buy, u(t, "1"), u(t, "60")); err == nil {
				ok.Add(1)
			}
		}()
	}
	wg.Wait()
	if ok.Load() != 16 {
		t.Fatalf("1000/60 allows 16 fills, got %d", ok.Load())
	}
	if got := cash(t, s, a.ID).String(); got != "40" {
		t.Fatalf("cash %s", got)
	}
	if err := s.Reconcile(context.Background(), a.ID); err != nil {
		t.Fatal(err)
	}
}

func TestReconcileDetectsTampering(t *testing.T) {
	s, db := openStore(t, filepath.Join(t.TempDir(), "a.db"))
	a := newAccount(t, s, "paper", "1000", "0")
	if _, err := db.Exec(`UPDATE virtual_balances SET amount = amount + 1 WHERE account_id = ?`, a.ID); err != nil {
		t.Fatal(err)
	}
	if err := s.Reconcile(context.Background(), a.ID); !errors.Is(err, ErrReconcile) {
		t.Fatalf("want ErrReconcile, got %v", err)
	}
}

func TestVenueIsolationAndGateway(t *testing.T) {
	s, _ := openStore(t, filepath.Join(t.TempDir(), "a.db"))
	quotes := NewStaticQuotes()
	if err := quotes.Set("BTC/USDT", 99, 101, time.Now()); err != nil {
		t.Fatal(err)
	}
	va := NewVenue(s, newAccount(t, s, "alpha", "10000", "0"), quotes)
	vb := NewVenue(s, newAccount(t, s, "beta", "10000", "0"), quotes)
	g := execution.NewGateway(risk.NewEngine(risk.DefaultLimits()))
	ctx := context.Background()

	if !execution.IsVirtual(va) {
		t.Fatal("ledger venue must be a virtual venue")
	}
	d, err := g.Place(ctx, va, adapter.Order{ClientOrderID: "c1", Symbol: "BTC/USDT", Side: adapter.SideBuy, Type: adapter.OrderTypeMarket, Size: 5}, 0)
	if err != nil {
		t.Fatal(err)
	}
	if d.Order.FilledAt != 101 {
		t.Fatalf("buy must fill at the ask, got %v", d.Order.FilledAt)
	}
	// Replaying the same tool call does not fill twice.
	if _, err := g.Place(ctx, va, adapter.Order{ClientOrderID: "c1", Symbol: "BTC/USDT", Side: adapter.SideBuy, Type: adapter.OrderTypeMarket, Size: 5}, 0); err != nil {
		t.Fatal(err)
	}
	pa, _ := va.GetPositions(ctx)
	pb, _ := vb.GetPositions(ctx)
	if len(pa) != 1 || pa[0].Size != 5 || pa[0].CurrentPrice != 99 {
		t.Fatalf("alpha positions %+v", pa)
	}
	if len(pb) != 0 {
		t.Fatalf("beta must not see alpha's position: %+v", pb)
	}
	if _, err := g.Place(ctx, vb, adapter.Order{Symbol: "BTC/USDT", Side: adapter.SideSell, Type: adapter.OrderTypeMarket, Size: 1}, 0); err == nil {
		t.Fatal("beta must not sell alpha's holdings")
	}
	balB, _ := vb.GetBalances(ctx)
	if len(balB) != 1 || balB[0].Total != 10000 {
		t.Fatalf("beta balance changed: %+v", balB)
	}
	if _, err := NewVenue(s, Account{ID: va.AccountID(), Name: "alpha"}, nil).GetPrice(ctx, "BTC/USDT"); !errors.Is(err, ErrNoQuoteSource) {
		t.Fatalf("venue without quotes: %v", err)
	}
}

func TestSyntheticQuotesDeterministicAndFresh(t *testing.T) {
	start := map[string]float64{"BTC/USDT": 65000, "ETH/USDT": 3000}
	clock := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	mk := func() *SyntheticQuotes {
		q, err := NewSyntheticQuotes(42, 5*time.Second, 2, 0.001, start)
		if err != nil {
			t.Fatal(err)
		}
		q.now = func() time.Time { return clock }
		q.start = clock
		return q
	}
	a, b := mk(), mk()
	clock = clock.Add(5 * time.Minute)
	pa, _ := a.GetPrice(context.Background(), "BTC/USDT")
	pb, _ := b.GetPrice(context.Background(), "BTC/USDT")
	if *pa != *pb {
		t.Fatalf("same seed must give the same path: %+v vs %+v", pa, pb)
	}
	if pa.Bid >= pa.Ask || pa.Timestamp.After(clock) || clock.Sub(pa.Timestamp) >= 5*time.Second {
		t.Fatalf("bad quote %+v at %v", pa, clock)
	}
	if pa.Last == 65000 {
		t.Fatal("walk did not advance")
	}
	if _, err := a.GetPrice(context.Background(), "XRP/USDT"); err == nil {
		t.Fatal("unknown symbol must error")
	}
	if _, err := NewSyntheticQuotes(1, 0, 1, 0.001, start); err == nil {
		t.Fatal("zero interval must be rejected")
	}
}

// Regression: a fill's read-then-write transaction must not fail with
// SQLITE_BUSY when another connection commits concurrently (observed in the
// container as "record order: database is locked").
func TestFillsSurviveConcurrentWriters(t *testing.T) {
	s, db := openStore(t, filepath.Join(t.TempDir(), "a.db"))
	a := newAccount(t, s, "paper", "1000000", "0")
	if _, err := db.Exec(`CREATE TABLE noise (id INTEGER PRIMARY KEY, v TEXT)`); err != nil {
		t.Fatal(err)
	}
	stop := make(chan struct{})
	var wg sync.WaitGroup
	for w := 0; w < 4; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				select {
				case <-stop:
					return
				default:
					db.Exec(`INSERT INTO noise (v) VALUES ('x')`)
				}
			}
		}()
	}
	var failures []error
	for i := 0; i < 200; i++ {
		if _, _, err := fill(s, a.ID, "", Buy, u(t, "0.001"), u(t, "100")); err != nil {
			failures = append(failures, err)
		}
	}
	close(stop)
	wg.Wait()
	if len(failures) > 0 {
		t.Fatalf("%d of 200 fills failed under concurrent writes, first: %v", len(failures), failures[0])
	}
	if err := s.Reconcile(context.Background(), a.ID); err != nil {
		t.Fatal(err)
	}
}

// Reusing a client order ID for a different order is a conflict, not a
// silent replay of the first fill (A10).
func TestIdempotencyConflictRejected(t *testing.T) {
	s, _ := openStore(t, filepath.Join(t.TempDir(), "a.db"))
	a := newAccount(t, s, "alpha", "10000", "0")
	if _, _, err := fill(s, a.ID, "k1", Buy, u(t, "1"), u(t, "100")); err != nil {
		t.Fatal(err)
	}
	if _, dup, err := fill(s, a.ID, "k1", Buy, u(t, "1"), u(t, "100")); err != nil || !dup {
		t.Fatalf("identical retry must replay: dup=%v err=%v", dup, err)
	}
	if _, _, err := fill(s, a.ID, "k1", Buy, u(t, "2"), u(t, "100")); !errors.Is(err, ErrIdempotencyConflict) {
		t.Fatalf("different quantity under the same key: %v", err)
	}
	if got := cash(t, s, a.ID); got != u(t, "9900") {
		t.Fatalf("cash %s", got)
	}
}

// Realized PnL net of fees is attributed to the UTC day of the fill and
// survives a restart (A06).
func TestRealizedOnDayBoundaryAndRestart(t *testing.T) {
	path := filepath.Join(t.TempDir(), "a.db")
	s, db := openStore(t, path)
	a := newAccount(t, s, "alpha", "10000", "0.001")
	day1 := time.Date(2026, 11, 27, 23, 59, 59, 0, time.UTC)
	s.now = func() time.Time { return day1 }
	fill(s, a.ID, "", Buy, u(t, "1"), u(t, "100")) // fee 0.1
	fill(s, a.ID, "", Sell, u(t, "1"), u(t, "90")) // -10 - 0.09
	s.now = func() time.Time { return day1.Add(2 * time.Second) }
	fill(s, a.ID, "", Buy, u(t, "1"), u(t, "100")) // fee 0.1 on day 2
	db.Close()

	s2, _ := openStore(t, path)
	r1, err := s2.RealizedOnDay(context.Background(), a.ID, day1)
	if err != nil || r1 != u(t, "-10.19") {
		t.Fatalf("day 1 realized %s (%v)", r1, err)
	}
	r2, _ := s2.RealizedOnDay(context.Background(), a.ID, day1.Add(time.Hour))
	if r2 != u(t, "-0.1") {
		t.Fatalf("day 2 realized %s", r2)
	}
}

// risingQuotes returns a higher ask on every call: a venue that re-quotes at
// fill time would fill at a price the gateway never risk-checked.
type risingQuotes struct{ n atomic.Int32 }

func (q *risingQuotes) GetPrice(_ context.Context, symbol string) (*adapter.Price, error) {
	p := 100 * float64(q.n.Add(1))
	return &adapter.Price{Symbol: symbol, Bid: p, Ask: p, Last: p, Timestamp: time.Now()}, nil
}

// The ledger venue fills at the quote snapshot the gateway authorized (A08).
func TestGatewayFillUsesAuthorizedQuote(t *testing.T) {
	s, _ := openStore(t, filepath.Join(t.TempDir(), "a.db"))
	v := NewVenue(s, newAccount(t, s, "alpha", "10000", "0"), &risingQuotes{})
	g := execution.NewGateway(risk.NewEngine(risk.DefaultLimits()))
	d, err := g.Place(context.Background(), v, adapter.Order{Symbol: "BTC/USDT", Side: adapter.SideBuy, Type: adapter.OrderTypeMarket, Size: 1}, 0)
	if err != nil {
		t.Fatal(err)
	}
	if d.Order.FilledAt != 100 {
		t.Fatalf("authorized at 100, filled at %v", d.Order.FilledAt)
	}
}

// Synthetic and replayed quotes say so (A13).
func TestQuoteProvenanceLabels(t *testing.T) {
	sq, err := NewSyntheticQuotes(1, time.Second, 10, 0.001, map[string]float64{"BTC/USDT": 100})
	if err != nil {
		t.Fatal(err)
	}
	p, _ := sq.GetPrice(context.Background(), "BTC/USDT")
	st := NewStaticQuotes()
	st.Set("BTC/USDT", 99, 101, time.Now())
	r, _ := st.GetPrice(context.Background(), "BTC/USDT")
	if p.Provenance != adapter.ProvenanceSynthetic || r.Provenance != adapter.ProvenanceReplay {
		t.Fatalf("labels %q %q", p.Provenance, r.Provenance)
	}
}

// A retried order returns the original fill without re-evaluation, after a
// restart too; a reused ID with a different payload is rejected (R02, R04).
func TestGatewayIdempotentRetryAndConflict(t *testing.T) {
	path := filepath.Join(t.TempDir(), "a.db")
	s, db := openStore(t, path)
	quotes := NewStaticQuotes()
	quotes.Set("BTC/USDT", 100, 100, time.Now())
	acct := newAccount(t, s, "alpha", "10000", "0")
	g := execution.NewGateway(risk.NewEngine(risk.DefaultLimits()))
	order := adapter.Order{ClientOrderID: "run1/call1", Symbol: "BTC/USDT", Side: adapter.SideBuy, Type: adapter.OrderTypeMarket, Size: 9}
	first, err := g.Place(context.Background(), NewVenue(s, acct, quotes), order, 0)
	if err != nil {
		t.Fatal(err)
	}
	db.Close()
	s2, _ := openStore(t, path)
	v2 := NewVenue(s2, acct, quotes)
	again, err := g.Place(context.Background(), v2, order, 0) // 9% held + 9% would exceed 10% if re-evaluated
	if err != nil || again.Order.ID != first.Order.ID {
		t.Fatalf("retry after restart: %v %+v", err, again.Order)
	}
	order.Size = 1
	if _, err := g.Place(context.Background(), v2, order, 0); !errors.Is(err, execution.ErrIdempotencyConflict) {
		t.Fatalf("conflicting reuse: %v", err)
	}
	if got := cash(t, s2, acct.ID); got != u(t, "9100") {
		t.Fatalf("cash %s", got)
	}
}
