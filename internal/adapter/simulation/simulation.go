// internal/adapter/simulation/simulation.go
package simulation

import (
	"context"
	"errors"
	"fmt"
	"math"
	"sync"
	"time"

	"github.com/Lord1Egypt/atum/internal/adapter"
)

// QuoteAsset is the single cash currency of a simulated account.
const QuoteAsset = "USDT"

// sizeEpsilon absorbs float64 rounding when a position is fully closed.
const sizeEpsilon = 1e-12

var (
	ErrUnsupportedOrder  = errors.New("simulation: unsupported order")
	ErrInsufficientFunds = errors.New("simulation: insufficient balance")
	ErrInsufficientHold  = errors.New("simulation: insufficient holdings")
	ErrNoQuote           = errors.New("simulation: no quote")
)

type quote struct {
	bid, ask float64
	at       time.Time
}

// SimAdapter is an in-memory fictional venue. Buys fill at the ask, sells at
// the bid, a proportional fee is charged in the quote asset, and only MARKET
// orders that reduce or open long positions are modeled. Amounts are float64
// until the persistent fixed-point ledger replaces this adapter's state.
type SimAdapter struct {
	mu             sync.RWMutex
	name           string
	connected      bool
	initialBalance float64
	feeRate        float64
	balances       map[string]float64
	positions      []adapter.Position
	orders         []adapter.Order
	quotes         map[string]quote
	nextOrderID    int
	now            func() time.Time
	// realized records each fill's realized PnL net of fees, for the
	// daily-loss limit.
	realized []realizedPnL
}

type realizedPnL struct {
	at  time.Time
	pnl float64
}

func New(name string, initialUSDT float64) *SimAdapter {
	return &SimAdapter{
		name:           name,
		initialBalance: initialUSDT,
		balances:       map[string]float64{QuoteAsset: initialUSDT},
		quotes:         make(map[string]quote),
		now:            time.Now,
	}
}

func (s *SimAdapter) Name() string { return s.name }

// VirtualOnly marks the simulator as an ATUM-owned fictional venue, the only
// kind the execution gateway routes orders to.
func (s *SimAdapter) VirtualOnly() {}

func (s *SimAdapter) Capabilities() adapter.AdapterCaps {
	return adapter.AdapterCaps{
		Name:       s.name,
		WebSocket:  false,
		Margin:     false,
		Futures:    false,
		OrderTypes: []adapter.OrderType{adapter.OrderTypeMarket},
	}
}

// FeeRate returns the proportional fee charged on each fill's notional.
func (s *SimAdapter) FeeRate() float64 {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.feeRate
}

// SetFeeRate sets the proportional fee charged on each fill's notional.
func (s *SimAdapter) SetFeeRate(rate float64) error {
	if math.IsNaN(rate) || math.IsInf(rate, 0) || rate < 0 || rate >= 1 {
		return fmt.Errorf("simulation: fee rate must be in [0, 1), got %v", rate)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.feeRate = rate
	return nil
}

// SetQuote records an observed bid/ask at the given observation time.
func (s *SimAdapter) SetQuote(symbol string, bid, ask float64, at time.Time) error {
	if !positive(bid) || !positive(ask) || bid > ask {
		return fmt.Errorf("simulation: invalid quote bid=%v ask=%v", bid, ask)
	}
	if at.IsZero() {
		return fmt.Errorf("simulation: quote time is required")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.quotes[symbol] = quote{bid: bid, ask: ask, at: at}
	return nil
}

// SetPrice records a zero-spread quote observed now. Prefer SetQuote when the
// source provides a bid and ask.
func (s *SimAdapter) SetPrice(symbol string, price float64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.quotes[symbol] = quote{bid: price, ask: price, at: s.now()}
}

func (s *SimAdapter) GetPrice(ctx context.Context, symbol string) (*adapter.Price, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	q, ok := s.quotes[symbol]
	if !ok {
		return nil, fmt.Errorf("%w for %s", ErrNoQuote, symbol)
	}
	return &adapter.Price{Symbol: symbol, Bid: q.bid, Ask: q.ask, Last: (q.bid + q.ask) / 2, Timestamp: q.at,
		Provenance: adapter.ProvenanceSimulated, Source: s.name}, nil
}

func (s *SimAdapter) GetCandles(ctx context.Context, symbol, timeframe string, limit int) ([]adapter.Candle, error) {
	return nil, fmt.Errorf("candles not available in simulation mode")
}

func (s *SimAdapter) GetOrderBook(ctx context.Context, symbol string, depth int) (*adapter.OrderBook, error) {
	return nil, fmt.Errorf("simulation: order book depth is not modeled")
}

func (s *SimAdapter) PlaceOrder(ctx context.Context, order adapter.Order) (*adapter.Order, error) {
	if order.Type != adapter.OrderTypeMarket {
		return nil, fmt.Errorf("%w: only MARKET orders are supported, got %q", ErrUnsupportedOrder, order.Type)
	}
	if order.Side != adapter.SideBuy && order.Side != adapter.SideSell {
		return nil, fmt.Errorf("%w: side %q", ErrUnsupportedOrder, order.Side)
	}
	if !positive(order.Size) {
		return nil, fmt.Errorf("%w: size must be a positive finite number", ErrUnsupportedOrder)
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	q, ok := s.quotes[order.Symbol]
	if !ok {
		return nil, fmt.Errorf("%w for %s", ErrNoQuote, order.Symbol)
	}
	return s.fillLocked(order, q)
}

// FillAtQuote fills a MARKET order at the given quote snapshot (buys at its
// ask, sells at its bid): the quote the execution gateway authorized.
func (s *SimAdapter) FillAtQuote(ctx context.Context, order adapter.Order, p adapter.Price) (*adapter.Order, error) {
	if order.Type != adapter.OrderTypeMarket || (order.Side != adapter.SideBuy && order.Side != adapter.SideSell) || !positive(order.Size) {
		return nil, fmt.Errorf("%w: MARKET BUY/SELL with a positive size is required", ErrUnsupportedOrder)
	}
	if p.Symbol != order.Symbol || !positive(p.Bid) || !positive(p.Ask) || p.Ask < p.Bid {
		return nil, fmt.Errorf("%w: unusable quote snapshot for %s", ErrNoQuote, order.Symbol)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.fillLocked(order, quote{bid: p.Bid, ask: p.Ask, at: p.Timestamp})
}

// RealizedPnLOnDay returns realized PnL net of fees for fills on the UTC
// calendar day containing day.
func (s *SimAdapter) RealizedPnLOnDay(ctx context.Context, day time.Time) (float64, error) {
	start := day.UTC().Truncate(24 * time.Hour)
	end := start.Add(24 * time.Hour)
	s.mu.RLock()
	defer s.mu.RUnlock()
	var sum float64
	for _, r := range s.realized {
		if t := r.at.UTC(); !t.Before(start) && t.Before(end) {
			sum += r.pnl
		}
	}
	return sum, nil
}

func (s *SimAdapter) fillLocked(order adapter.Order, q quote) (*adapter.Order, error) {
	var price, fee, pnl float64
	if order.Side == adapter.SideBuy {
		price = q.ask
		notional := price * order.Size
		fee = notional * s.feeRate
		if s.balances[QuoteAsset] < notional+fee {
			return nil, fmt.Errorf("%w: need %f, have %f", ErrInsufficientFunds, notional+fee, s.balances[QuoteAsset])
		}
		s.balances[QuoteAsset] -= notional + fee
		s.addPosition(order.Symbol, order.Size, price)
		pnl = -fee
	} else {
		price = q.bid
		if held := s.heldLocked(order.Symbol); held+sizeEpsilon < order.Size {
			return nil, fmt.Errorf("%w: hold %g %s, sell %g", ErrInsufficientHold, held, order.Symbol, order.Size)
		}
		notional := price * order.Size
		fee = notional * s.feeRate
		pnl = (price-s.entryLocked(order.Symbol))*order.Size - fee
		s.reducePosition(order.Symbol, order.Size)
		s.balances[QuoteAsset] += notional - fee
	}

	s.nextOrderID++
	filled := order
	filled.ID = fmt.Sprintf("sim-%d", s.nextOrderID)
	filled.Status = adapter.OrderStatusFilled
	filled.FilledAt = price
	filled.Fee = fee
	filled.Exchange = s.name
	filled.CreatedAt = s.now()
	s.orders = append(s.orders, filled)
	s.realized = append(s.realized, realizedPnL{at: filled.CreatedAt, pnl: pnl})

	return &filled, nil
}

func (s *SimAdapter) entryLocked(symbol string) float64 {
	for _, p := range s.positions {
		if p.Symbol == symbol && p.Side == adapter.SideBuy {
			return p.EntryPrice
		}
	}
	return 0
}

func (s *SimAdapter) heldLocked(symbol string) float64 {
	for _, p := range s.positions {
		if p.Symbol == symbol && p.Side == adapter.SideBuy {
			return p.Size
		}
	}
	return 0
}

func (s *SimAdapter) addPosition(symbol string, size, price float64) {
	for i, p := range s.positions {
		if p.Symbol == symbol && p.Side == adapter.SideBuy {
			totalCost := p.EntryPrice*p.Size + price*size
			totalSize := p.Size + size
			s.positions[i].EntryPrice = totalCost / totalSize
			s.positions[i].Size = totalSize
			return
		}
	}
	s.positions = append(s.positions, adapter.Position{
		Symbol: symbol, Side: adapter.SideBuy, Size: size, EntryPrice: price,
		CurrentPrice: price, PnL: 0, Exchange: s.name, OpenedAt: s.now(),
	})
}

func (s *SimAdapter) reducePosition(symbol string, size float64) {
	for i, p := range s.positions {
		if p.Symbol == symbol && p.Side == adapter.SideBuy {
			s.positions[i].Size -= size
			if s.positions[i].Size <= sizeEpsilon {
				s.positions = append(s.positions[:i], s.positions[i+1:]...)
			}
			return
		}
	}
}

func (s *SimAdapter) CancelOrder(ctx context.Context, orderID string) error {
	return fmt.Errorf("%w: market orders fill immediately; there are no resting orders to cancel", ErrUnsupportedOrder)
}

// GetOpenOrders returns no orders: only immediately filled MARKET orders exist.
func (s *SimAdapter) GetOpenOrders(ctx context.Context) ([]adapter.Order, error) {
	return []adapter.Order{}, nil
}

func (s *SimAdapter) GetBalances(ctx context.Context) ([]adapter.Balance, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var balances []adapter.Balance
	for asset, amount := range s.balances {
		balances = append(balances, adapter.Balance{Asset: asset, Free: amount, Total: amount})
	}
	return balances, nil
}

// GetPositions marks long positions at the bid, the price they could be sold at.
func (s *SimAdapter) GetPositions(ctx context.Context) ([]adapter.Position, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	result := make([]adapter.Position, len(s.positions))
	for i, p := range s.positions {
		result[i] = p
		if q, ok := s.quotes[p.Symbol]; ok {
			result[i].CurrentPrice = q.bid
			result[i].PnL = (q.bid - p.EntryPrice) * p.Size
		}
	}
	return result, nil
}

func (s *SimAdapter) Connect(ctx context.Context) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.connected = true
	return nil
}

func (s *SimAdapter) Disconnect() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.connected = false
	return nil
}

func (s *SimAdapter) IsConnected() bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.connected
}

func positive(v float64) bool {
	return v > 0 && !math.IsInf(v, 0) && !math.IsNaN(v)
}
