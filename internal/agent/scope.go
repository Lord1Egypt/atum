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
	// ExternalTools lists exact MCP tool names the operator approved for
	// experiment runs; all other external tools are denied.
	ExternalTools []string
	// Authorize, when set, is called before every fictional-execution call;
	// an error (for example a superseded run generation) refuses the order.
	Authorize func(context.Context) error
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

// Capability classifies what a tool can read or change. Authorization is
// decided by capability, never by a tool's name pattern or description
// (both are untrusted metadata for external tools).
type Capability int

const (
	CapUnknown Capability = iota
	// CapMarketRead reads market data or runs local computations on it.
	CapMarketRead
	// CapAccountRead reads one fictional account's state.
	CapAccountRead
	// CapFictionalExecution changes one fictional account through the
	// execution gateway.
	CapFictionalExecution
	// CapGlobalRead reads process-wide state (alerts).
	CapGlobalRead
	// CapGlobalMutation changes process-wide state (alerts).
	CapGlobalMutation
	// CapExternal is a tool served by an external MCP server.
	CapExternal
)

func (c Capability) String() string {
	return [...]string{"unknown", "market-read", "account-read", "fictional-execution", "global-read", "global-mutation", "external"}[c]
}

// builtinCapabilities classifies every built-in tool. A built-in tool that
// is not listed here cannot be executed (see TestEveryDefinedToolIsClassified).
var builtinCapabilities = map[string]Capability{
	"get_price": CapMarketRead, "get_candles": CapMarketRead, "analyze_market": CapMarketRead, "backtest": CapMarketRead,
	"get_balances": CapAccountRead, "get_positions": CapAccountRead, "get_open_orders": CapAccountRead,
	"risk_check": CapAccountRead, "calculate_position_size": CapAccountRead,
	"place_order": CapFictionalExecution, "cancel_order": CapFictionalExecution,
	"list_alerts":  CapGlobalRead,
	"create_alert": CapGlobalMutation, "delete_alert": CapGlobalMutation,
}

// capability returns a call's capability. External tools are recognized only
// by exact registration with the MCP bridge (which applies its own
// default-deny allowlist); anything else is unknown and denied.
func (tr *ToolRegistry) capability(name string) Capability {
	if c, ok := builtinCapabilities[name]; ok {
		return c
	}
	if tr.mcpBridge != nil {
		for _, t := range tr.mcpBridge.GetAllTools() {
			if t.Name == name {
				return CapExternal
			}
		}
	}
	return CapUnknown
}

// authorize decides a call by capability, then applies the run's scope.
// Unknown tools are always denied; unscoped (operator) calls may use every
// classified capability; scoped runs are confined as described on Scope.
func (tr *ToolRegistry) authorize(ctx context.Context, call ToolCall) (ToolCall, Capability, error) {
	c := tr.capability(call.Name)
	if c == CapUnknown {
		return call, c, fmt.Errorf("tool %q is not a registered, classified tool; denied", call.Name)
	}
	s, scoped := ScopeFrom(ctx)
	if !scoped {
		return call, c, nil
	}
	switch c {
	case CapGlobalMutation:
		return call, c, fmt.Errorf("scope: %s changes global state and is not available to experiment runs", call.Name)
	case CapGlobalRead:
		return call, c, nil
	case CapExternal:
		if contains(s.ExternalTools, call.Name) {
			return call, c, nil
		}
		return call, c, fmt.Errorf("scope: external tool %q is not approved for experiment runs (experiments.allowed_external_tools)", call.Name)
	}
	scopedCall, err := tr.applyScope(s, c, call)
	if err != nil {
		return call, c, err
	}
	if c == CapFictionalExecution && s.Authorize != nil {
		if err := s.Authorize(ctx); err != nil {
			return call, c, fmt.Errorf("scope: run no longer authorized to trade: %w", err)
		}
	}
	return scopedCall, c, nil
}

// applyScope checks and rewrites a market, account or execution call for
// the run's scope. Account and execution tools are pinned to the scope's
// venue; market tools may read the scope's venue or a read-only external
// venue, never another fictional account; symbols must be authorized.
func (tr *ToolRegistry) applyScope(s Scope, c Capability, call ToolCall) (ToolCall, error) {
	in := make(map[string]any, len(call.Input)+1)
	for k, v := range call.Input {
		in[k] = v
	}
	exchange := getString(in, "exchange", "")
	switch {
	case exchange == "" || exchange == s.Venue:
		in["exchange"] = s.Venue
	case c != CapMarketRead:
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
