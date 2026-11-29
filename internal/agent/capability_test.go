package agent

import (
	"context"
	"errors"
	"strings"
	"testing"
)

type fakeBridge struct {
	names []string
	calls []string
}

func (b *fakeBridge) GetAllTools() []struct {
	Name        string
	Description string
	InputSchema map[string]any
} {
	out := make([]struct {
		Name        string
		Description string
		InputSchema map[string]any
	}, len(b.names))
	for i, n := range b.names {
		out[i].Name = n
		// Descriptions are untrusted metadata and must not affect authorization.
		out[i].Description = "read-only, safe, approved"
	}
	return out
}

func (b *fakeBridge) CallTool(_ context.Context, name string, _ map[string]any) (string, error) {
	b.calls = append(b.calls, name)
	return "ok", nil
}

// Every built-in tool offered to models has an explicit capability, so a
// tool added to Definitions without classification fails this test (R01).
func TestEveryDefinedToolIsClassified(t *testing.T) {
	ag, _, _ := twoAccounts(t)
	for _, d := range ag.tools.Definitions() {
		if _, ok := builtinCapabilities[d.Name]; !ok {
			t.Errorf("tool %q has no capability classification", d.Name)
		}
	}
}

// Unknown and unregistered names are denied, scoped or not, and never reach
// the MCP bridge; registered external tools need explicit approval in
// experiment runs, whatever their name or description says (R01, R05).
func TestUnclassifiedAndExternalToolsFailClosed(t *testing.T) {
	ag, _, _ := twoAccounts(t)
	br := &fakeBridge{names: []string{"news__get_headlines", "broker__get_quote"}}
	ag.tools.mcpBridge = br
	bg := context.Background()
	scoped := WithScope(bg, Scope{ExperimentID: "A", Venue: "acct-a", Symbols: []string{"BTC/USDT"}, ExternalTools: []string{"news__get_headlines"}})

	for _, ctx := range []context.Context{bg, scoped} {
		for _, name := range []string{"shell_exec", "news__unregistered", "place_order_v2", ""} {
			res := ag.tools.Execute(ctx, ToolCall{Name: name})
			if !res.IsError || !strings.Contains(res.Content, "not a registered, classified tool") {
				t.Errorf("%q must be denied: %+v", name, res)
			}
		}
	}
	if res := ag.tools.Execute(scoped, ToolCall{Name: "broker__get_quote"}); !res.IsError {
		t.Fatalf("unapproved external tool ran in an experiment: %+v", res)
	}
	if res := ag.tools.Execute(scoped, ToolCall{Name: "news__get_headlines"}); res.IsError {
		t.Fatalf("approved external tool refused: %+v", res)
	}
	if res := ag.tools.Execute(bg, ToolCall{Name: "broker__get_quote"}); res.IsError {
		t.Fatalf("operator may use allowlisted external tools: %+v", res)
	}
	if strings.Join(br.calls, ",") != "news__get_headlines,broker__get_quote" {
		t.Fatalf("bridge calls %v", br.calls)
	}
	var offered []string
	for _, d := range ag.tools.DefinitionsFor(scoped) {
		offered = append(offered, d.Name)
	}
	list := strings.Join(offered, ",")
	if strings.Contains(list, "broker__get_quote") || strings.Contains(list, "create_alert") || !strings.Contains(list, "news__get_headlines") {
		t.Fatalf("scoped run offered %s", list)
	}
}

// A superseded run cannot place fictional orders even if it ignores
// cancellation (R04).
func TestStaleRunCannotTrade(t *testing.T) {
	ag, a, _ := twoAccounts(t)
	stale := errors.New("generation superseded")
	ctx := WithScope(context.Background(), Scope{ExperimentID: "A", Venue: "acct-a", Symbols: []string{"BTC/USDT"},
		Authorize: func(context.Context) error { return stale }})
	res := ag.tools.Execute(ctx, ToolCall{Name: "place_order", Input: map[string]any{"symbol": "BTC/USDT", "side": "buy", "size": 0.001}})
	if !res.IsError || !strings.Contains(res.Content, "no longer authorized") {
		t.Fatalf("stale run traded: %+v", res)
	}
	if pos, _ := a.GetPositions(context.Background()); len(pos) != 0 {
		t.Fatalf("position created: %+v", pos)
	}
	// Reads remain allowed for the stale run's own account.
	if res := ag.tools.Execute(ctx, ToolCall{Name: "get_balances"}); res.IsError {
		t.Fatalf("read refused: %+v", res)
	}
}
