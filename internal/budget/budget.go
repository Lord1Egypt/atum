// Package budget enforces model-spending limits per provider request.
//
// Before every provider HTTP request the caller reserves a conservative upper
// bound (input tokens <= request bytes + overhead, output tokens <= the
// max-output parameter sent with the request). A request that would exceed
// the limit is never sent. After the response the reservation is settled
// with the actual reported usage; when usage is missing or the outcome is
// unknown the full reservation is charged.
package budget

import (
	"context"
	"errors"
	"fmt"
	"math"
)

var (
	// ErrExhausted means the request's upper bound does not fit the budget.
	ErrExhausted = errors.New("budget: limit would be exceeded; request not sent")
	// ErrUndeterminable means earlier spending could not be determined; no
	// further requests are allowed until an operator resumes.
	ErrUndeterminable = errors.New("budget: spending could not be determined; requests blocked")
	// ErrInvalid means a usage or price value was negative, non-finite or out of range.
	ErrInvalid = errors.New("budget: invalid usage or price value")
)

// RequestOverheadTokens is added to the byte-length bound for message
// framing a provider may count beyond the request body.
const RequestOverheadTokens = 256

// Bound is the worst case for one provider request.
type Bound struct {
	InputTokens  int64
	OutputTokens int64
}

// UpperBound returns a conservative bound for a request whose JSON body has
// bodyBytes bytes and whose max-output parameter is maxOutput. Tokenizers
// emit at most one token per byte of UTF-8 input, so body bytes bound the
// input tokens.
func UpperBound(bodyBytes, maxOutput int) (Bound, error) {
	if bodyBytes < 0 || maxOutput <= 0 {
		return Bound{}, fmt.Errorf("%w: the model's max output tokens must be set (agent.model.max_tokens > 0) under a budget", ErrInvalid)
	}
	return Bound{InputTokens: int64(bodyBytes) + RequestOverheadTokens, OutputTokens: int64(maxOutput)}, nil
}

// Usage is what a provider reported for one request.
type Usage struct {
	InputTokens  int64
	OutputTokens int64
	// Known is false when the response carried no usage metadata.
	Known bool
}

// Validate rejects negative counts.
func (u Usage) Validate() error {
	if u.InputTokens < 0 || u.OutputTokens < 0 {
		return fmt.Errorf("%w: negative token count", ErrInvalid)
	}
	return nil
}

// Prices are USD per token.
type Prices struct {
	Input, Output float64
}

// Validate rejects negative, NaN or infinite prices.
func (p Prices) Validate() error {
	for _, v := range []float64{p.Input, p.Output} {
		if math.IsNaN(v) || math.IsInf(v, 0) || v < 0 {
			return fmt.Errorf("%w: price %v", ErrInvalid, v)
		}
	}
	return nil
}

// Cost of a token count at these prices.
func (p Prices) Cost(in, out int64) float64 {
	return float64(in)*p.Input + float64(out)*p.Output
}

// Outcome of a reserved request.
type Outcome int

const (
	// NotSent: the request never left the process; nothing is charged.
	NotSent Outcome = iota
	// Completed: a response arrived; Usage says what was reported.
	Completed
	// Failed: the request was sent but failed, timed out or was cancelled;
	// the full reservation is charged.
	Failed
)

// Ticket is one reservation. Settle must be called exactly once.
type Ticket interface {
	Settle(o Outcome, u Usage) error
}

// Meter reserves and settles spending for one budget holder.
type Meter interface {
	Reserve(ctx context.Context, b Bound) (Ticket, error)
}

type ctxKey struct{}

// WithMeter attaches a meter to a context; provider calls made with that
// context are metered.
func WithMeter(ctx context.Context, m Meter) context.Context {
	return context.WithValue(ctx, ctxKey{}, m)
}

// FromContext returns the meter, or nil when the call is not budgeted.
func FromContext(ctx context.Context) Meter {
	m, _ := ctx.Value(ctxKey{}).(Meter)
	return m
}

// All combines meters: a request is admitted only if every meter admits
// it (for example an experiment budget and the global daily budget). If a
// later meter refuses, earlier reservations are released.
func All(meters ...Meter) Meter {
	var ms []Meter
	for _, m := range meters {
		if m != nil {
			ms = append(ms, m)
		}
	}
	return allMeter(ms)
}

type allMeter []Meter

func (a allMeter) Reserve(ctx context.Context, b Bound) (Ticket, error) {
	if len(a) == 0 {
		return nil, fmt.Errorf("%w: no budget meter configured", ErrUndeterminable)
	}
	tickets := make(allTicket, 0, len(a))
	for _, m := range a {
		t, err := m.Reserve(ctx, b)
		if err != nil {
			// A release that fails leaves the earlier reservation held,
			// which is charged at the latest on restart (conservative).
			if rerr := tickets.Settle(NotSent, Usage{}); rerr != nil {
				return nil, errors.Join(err, rerr)
			}
			return nil, err
		}
		tickets = append(tickets, t)
	}
	return tickets, nil
}

type allTicket []Ticket

// Settle settles every reservation and returns the first error.
func (a allTicket) Settle(o Outcome, u Usage) error {
	var first error
	for _, t := range a {
		if err := t.Settle(o, u); err != nil && first == nil {
			first = err
		}
	}
	return first
}
