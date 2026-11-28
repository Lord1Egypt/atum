package agent

import (
	"context"
	"fmt"
	"strings"

	"github.com/google/uuid"

	"github.com/Lord1Egypt/atum/internal/execution"
)

// Scope confines a run (an experiment cycle) to one fictional account and a
// set of symbols. It is enforced in ToolRegistry.Execute, independently of
// any prompt.
type Scope struct {
	ExperimentID string
	Venue        string
	Symbols      []string
}

type scopeKey struct{}

type runIDKey struct{}

func withRunID(ctx context.Context, id string) context.Context {
	return context.WithValue(ctx, runIDKey{}, id)
}

// idempotencyKey namespaces a tool-call ID by the run (and experiment, when
// scoped). Without a run ID a fresh random one is used, so a key is never
// shared by accident.
func idempotencyKey(ctx context.Context, callID string) string {
	run, _ := ctx.Value(runIDKey{}).(string)
	if run == "" {
		run = uuid.NewString()
	}
	if s, ok := ScopeFrom(ctx); ok && s.ExperimentID != "" {
		return s.ExperimentID + "/" + run + "/" + callID
	}
	return run + "/" + callID
}

// WithScope returns a context whose tool calls are confined to s.
func WithScope(ctx context.Context, s Scope) context.Context {
	return context.WithValue(ctx, scopeKey{}, s)
}

// ScopeFrom returns the run's scope, if any.
func ScopeFrom(ctx context.Context) (Scope, bool) {
	s, ok := ctx.Value(scopeKey{}).(Scope)
	return s, ok
}

func (s Scope) allowsSymbol(sym string) bool {
	for _, x := range s.Symbols {
		if strings.EqualFold(x, sym) {
			return true
		}
	}
	return false
}

// Tools that read or change the state of one account.
var accountTools = map[string]bool{
	"get_balances": true, "get_positions": true, "risk_check": true, "calculate_position_size": true,
	"place_order": true, "cancel_order": true, "get_open_orders": true,
}

// Tools that read market data only.
var marketTools = map[string]bool{"get_price": true, "get_candles": true, "analyze_market": true, "backtest": true}

// Tools that change global (non-account) state and are not available to a
// scoped run.
var globalMutations = map[string]bool{"create_alert": true, "delete_alert": true}

// applyScope checks and rewrites a call for the run's scope. Account tools
// are pinned to the scope's venue; market tools may read the scope's venue
// or a read-only external venue, never another fictional account; symbols
// must be authorized.
func (tr *ToolRegistry) applyScope(s Scope, call ToolCall) (ToolCall, error) {
	if globalMutations[call.Name] {
		return call, fmt.Errorf("scope: %s is not available to experiment runs", call.Name)
	}
	if !accountTools[call.Name] && !marketTools[call.Name] {
		return call, nil // read-only tools (list_alerts, allowlisted MCP tools)
	}
	in := make(map[string]any, len(call.Input)+1)
	for k, v := range call.Input {
		in[k] = v
	}
	exchange := getString(in, "exchange", "")
	switch {
	case exchange == "" || exchange == s.Venue:
		in["exchange"] = s.Venue
	case accountTools[call.Name]:
		return call, fmt.Errorf("scope: this run may only use account %q, not %q", s.Venue, exchange)
	default:
		adp, ok := tr.adapters[exchange]
		if !ok || execution.IsVirtual(adp) {
			return call, fmt.Errorf("scope: venue %q is not readable by this run", exchange)
		}
	}
	if sym := getString(in, "symbol", ""); sym != "" && !s.allowsSymbol(sym) {
		return call, fmt.Errorf("scope: symbol %q is not authorized for this run (allowed: %s)", sym, strings.Join(s.Symbols, ", "))
	}
	if call.Name == "place_order" && getString(in, "symbol", "") == "" {
		return call, fmt.Errorf("scope: place_order needs an authorized symbol")
	}
	call.Input = in
	return call, nil
}
