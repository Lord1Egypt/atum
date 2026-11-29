package agent

import (
	"bytes"
	"context"
	"fmt"
	"net/http"

	"github.com/Lord1Egypt/atum/internal/budget"
	"github.com/Lord1Egypt/atum/internal/provider"
)

// SetGlobalMeter sets the process-wide budget charged for every request
// this agent sends (dashboard chat and experiments alike).
func (a *Agent) SetGlobalMeter(m *budget.DailyMeter) { a.global = m }

// providerCall sends one provider request. It first reserves a conservative
// upper bound for this exact request (body bytes for input, the configured
// max output tokens for output) in every applicable budget: the context's
// meter (an experiment) and the global daily meter priced for this
// provider. It refuses to send if any budget would be exceeded, and also
// when no budget applies at all (there is no unmetered path). On transport,
// read or status errors the reservation is charged in full. On success it
// returns the body and a function the caller must call once with the
// parsed usage.
func (a *Agent) providerCall(ctx context.Context, prov provider.Resolved, endpoint string, raw []byte) ([]byte, func(budget.Usage) error, error) {
	var global budget.Meter
	if a.global != nil {
		in, out, known := prov.Prices()
		global = a.global.Priced(budget.Prices{Input: in, Output: out}, known)
	}
	bound, err := budget.UpperBound(len(raw), a.cfg.Agent.Model.MaxTokens)
	if err != nil {
		return nil, nil, err
	}
	ticket, err := budget.All(budget.FromContext(ctx), global).Reserve(ctx, bound)
	if err != nil {
		return nil, nil, err
	}
	settle := func(o budget.Outcome, u budget.Usage) error {
		if ticket == nil {
			return nil
		}
		return ticket.Settle(o, u)
	}

	req, err := http.NewRequestWithContext(ctx, "POST", endpoint, bytes.NewReader(raw))
	if err != nil {
		if serr := settle(budget.NotSent, budget.Usage{}); serr != nil {
			return nil, nil, serr
		}
		return nil, nil, err
	}
	prov.Apply(req, a.sessionID)
	resp, err := prov.Client().Do(req)
	if err != nil {
		// The request may have reached the provider (timeouts, cancellation):
		// charge the reservation.
		if serr := settle(budget.Failed, budget.Usage{}); serr != nil {
			return nil, nil, serr
		}
		return nil, nil, fmt.Errorf("%s request failed: %w", prov.ID, err)
	}
	body, err := provider.ReadBody(resp)
	if err != nil {
		if serr := settle(budget.Failed, budget.Usage{}); serr != nil {
			return nil, nil, serr
		}
		return nil, nil, fmt.Errorf("%s response: %w", prov.ID, err)
	}
	if resp.StatusCode != 200 {
		if serr := settle(budget.Failed, budget.Usage{}); serr != nil {
			return nil, nil, serr
		}
		return nil, nil, provider.StatusError(prov.ID, resp, body)
	}
	return body, func(u budget.Usage) error { return settle(budget.Completed, u) }, nil
}

// add records one provider call's usage and settles its reservation. Usage
// from earlier successful calls is kept even if a later call fails.
func (t *Usage) add(u budget.Usage, done func(budget.Usage) error) error {
	if err := u.Validate(); err != nil {
		done(budget.Usage{}) // charge the reservation; the reported values are unusable
		return err
	}
	if err := done(u); err != nil {
		return err
	}
	if !u.Known {
		t.Unknown = true
		return nil
	}
	t.InputTokens += int(u.InputTokens)
	t.OutputTokens += int(u.OutputTokens)
	return nil
}
