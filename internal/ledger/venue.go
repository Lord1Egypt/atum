package ledger

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/Lord1Egypt/atum/internal/adapter"
)

// QuoteSource supplies observed prices for the venue. It must report the
// observation time, not the time of the call.
type QuoteSource interface {
	GetPrice(ctx context.Context, symbol string) (*adapter.Price, error)
}

// ErrNoQuoteSource means the venue has no configured market data.
var ErrNoQuoteSource = errors.New("ledger venue: no quote source configured")

// StaticQuotes is an in-memory QuoteSource for fixtures and replay.
type StaticQuotes struct {
	mu     sync.RWMutex
	quotes map[string]adapter.Price
}

func NewStaticQuotes() *StaticQuotes { return &StaticQuotes{quotes: map[string]adapter.Price{}} }

// Set records an observed bid/ask.
func (q *StaticQuotes) Set(symbol string, bid, ask float64, at time.Time) error {
	if !(bid > 0 && ask >= bid) || at.IsZero() {
		return fmt.Errorf("ledger venue: invalid quote %s bid=%v ask=%v", symbol, bid, ask)
	}
	q.mu.Lock()
	defer q.mu.Unlock()
	q.quotes[symbol] = adapter.Price{Symbol: symbol, Bid: bid, Ask: ask, Last: (bid + ask) / 2, Timestamp: at,
		Provenance: adapter.ProvenanceReplay, Source: "static-quotes"}
	return nil
}

func (q *StaticQuotes) GetPrice(_ context.Context, symbol string) (*adapter.Price, error) {
	q.mu.RLock()
	defer q.mu.RUnlock()
	p, ok := q.quotes[symbol]
	if !ok {
		return nil, fmt.Errorf("ledger venue: no quote for %s", symbol)
	}
	return &p, nil
}

// Venue is an ATUM virtual venue bound to one persistent ledger account. It
// accepts MARKET orders only and fills buys at the ask and sells at the bid.
type Venue struct {
	store     *Store
	accountID string
	name      string
	quotes    QuoteSource

	mu        sync.RWMutex
	connected bool
}

// NewVenue binds a venue to an existing account. quotes may be nil, in which
// case every price request and order fails with ErrNoQuoteSource.
func NewVenue(store *Store, account Account, quotes QuoteSource) *Venue {
	return &Venue{store: store, accountID: account.ID, name: account.Name, quotes: quotes}
}

func (v *Venue) VirtualOnly() {}

func (v *Venue) Name() string { return v.name }

// AccountID returns the bound ledger account.
func (v *Venue) AccountID() string { return v.accountID }

func (v *Venue) Capabilities() adapter.AdapterCaps {
	return adapter.AdapterCaps{Name: v.name, OrderTypes: []adapter.OrderType{adapter.OrderTypeMarket}}
}

func (v *Venue) GetPrice(ctx context.Context, symbol string) (*adapter.Price, error) {
	if v.quotes == nil {
		return nil, ErrNoQuoteSource
	}
	return v.quotes.GetPrice(ctx, symbol)
}

func (v *Venue) GetCandles(context.Context, string, string, int) ([]adapter.Candle, error) {
	return nil, fmt.Errorf("ledger venue: candles are served by market-data adapters, not the virtual venue")
}

func (v *Venue) GetOrderBook(context.Context, string, int) (*adapter.OrderBook, error) {
	return nil, fmt.Errorf("ledger venue: order book depth is not modeled")
}

func (v *Venue) PlaceOrder(ctx context.Context, order adapter.Order) (*adapter.Order, error) {
	q, err := v.GetPrice(ctx, order.Symbol)
	if err != nil {
		return nil, err
	}
	return v.FillAtQuote(ctx, order, *q)
}

// FillAtQuote fills a MARKET order at the given quote snapshot (buys at its
// ask, sells at its bid): the quote the execution gateway authorized.
func (v *Venue) FillAtQuote(ctx context.Context, order adapter.Order, q adapter.Price) (*adapter.Order, error) {
	if order.Type != adapter.OrderTypeMarket {
		return nil, fmt.Errorf("%w: only MARKET orders are supported", ErrInvalid)
	}
	var side Side
	switch order.Side {
	case adapter.SideBuy:
		side = Buy
	case adapter.SideSell:
		side = Sell
	default:
		return nil, fmt.Errorf("%w: side %q", ErrInvalid, order.Side)
	}
	qty, err := FromFloat(order.Size)
	if err != nil || qty <= 0 {
		return nil, fmt.Errorf("%w: size must be a positive finite number", ErrInvalid)
	}
	if q.Symbol != order.Symbol || q.Ask < q.Bid {
		return nil, fmt.Errorf("%w: quote snapshot does not match %s", ErrInvalid, order.Symbol)
	}
	ref := q.Ask
	if side == Sell {
		ref = q.Bid
	}
	price, err := FromFloat(ref)
	if err != nil || price <= 0 {
		return nil, fmt.Errorf("%w: unusable quote for %s", ErrInvalid, order.Symbol)
	}

	rec, _, err := v.store.Fill(ctx, FillRequest{
		AccountID: v.accountID, ClientOrderID: order.ClientOrderID, Symbol: order.Symbol,
		Side: side, Quantity: qty, Price: price, QuoteTime: q.Timestamp,
	})
	if err != nil {
		return nil, err
	}
	return toAdapterOrder(rec, v.name), nil
}

// OrderByClientID returns an earlier fill recorded under this client order
// ID, so the gateway can replay it instead of re-evaluating a retry.
func (v *Venue) OrderByClientID(ctx context.Context, clientID string) (*adapter.Order, bool, error) {
	o, ok, err := v.store.OrderByClientID(ctx, v.accountID, clientID)
	if err != nil || !ok {
		return nil, ok, err
	}
	return toAdapterOrder(o, v.name), true, nil
}

func toAdapterOrder(o Order, venue string) *adapter.Order {
	side := adapter.SideBuy
	if o.Side == Sell {
		side = adapter.SideSell
	}
	return &adapter.Order{
		ID: o.ID, ClientOrderID: o.ClientOrderID, Symbol: o.Symbol, Side: side, Type: adapter.OrderTypeMarket,
		Size: o.Quantity.Float(), Status: adapter.OrderStatusFilled, Exchange: venue,
		FilledAt: o.Price.Float(), Fee: o.Fee.Float(), CreatedAt: o.CreatedAt,
	}
}

// RealizedPnLOnDay returns realized PnL net of fees for fills on the UTC day
// containing day.
func (v *Venue) RealizedPnLOnDay(ctx context.Context, day time.Time) (float64, error) {
	u, err := v.store.RealizedOnDay(ctx, v.accountID, day)
	if err != nil {
		return 0, err
	}
	return u.Float(), nil
}

func (v *Venue) CancelOrder(context.Context, string) error {
	return fmt.Errorf("%w: market orders fill immediately; there are no resting orders to cancel", ErrInvalid)
}

func (v *Venue) GetOpenOrders(context.Context) ([]adapter.Order, error) {
	return []adapter.Order{}, nil
}

// FeeRate returns the account's proportional fee, for cost checks before a
// fill. It returns 1 (all cash) if the account cannot be read, so the check
// fails closed.
func (v *Venue) FeeRate() float64 {
	acct, err := v.store.Account(context.Background(), v.accountID)
	if err != nil {
		return 1
	}
	return acct.FeeRate.Float()
}

func (v *Venue) GetBalances(ctx context.Context) ([]adapter.Balance, error) {
	acct, err := v.store.Account(ctx, v.accountID)
	if err != nil {
		return nil, err
	}
	bals, err := v.store.Balances(ctx, v.accountID)
	if err != nil {
		return nil, err
	}
	var out []adapter.Balance
	for _, b := range bals {
		if b.Asset == acct.QuoteAsset {
			out = append(out, adapter.Balance{Asset: b.Asset, Free: b.Amount.Float(), Total: b.Amount.Float()})
		}
	}
	return out, nil
}

// GetPositions reports instrument holdings as long positions marked at the bid
// when a quote is available, otherwise at cost basis (PnL 0).
func (v *Venue) GetPositions(ctx context.Context) ([]adapter.Position, error) {
	acct, err := v.store.Account(ctx, v.accountID)
	if err != nil {
		return nil, err
	}
	bals, err := v.store.Balances(ctx, v.accountID)
	if err != nil {
		return nil, err
	}
	out := []adapter.Position{}
	for _, b := range bals {
		if b.Asset == acct.QuoteAsset || b.Amount <= 0 {
			continue
		}
		size := b.Amount.Float()
		entry := b.Cost.Float() / size
		p := adapter.Position{Symbol: b.Asset, Side: adapter.SideBuy, Size: size, EntryPrice: entry, CurrentPrice: entry, Exchange: v.name}
		if v.quotes != nil {
			if q, err := v.quotes.GetPrice(ctx, b.Asset); err == nil {
				p.CurrentPrice = q.Bid
				p.PnL = (q.Bid - entry) * size
			}
		}
		out = append(out, p)
	}
	return out, nil
}

func (v *Venue) Connect(context.Context) error {
	v.mu.Lock()
	defer v.mu.Unlock()
	v.connected = true
	return nil
}

func (v *Venue) Disconnect() error {
	v.mu.Lock()
	defer v.mu.Unlock()
	v.connected = false
	return nil
}

func (v *Venue) IsConnected() bool {
	v.mu.RLock()
	defer v.mu.RUnlock()
	return v.connected
}
