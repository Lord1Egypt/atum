package agent

import (
	"context"
	"errors"
	"fmt"
	"github.com/Lord1Egypt/atum/internal/database"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Lord1Egypt/atum/internal/adapter"
	"github.com/Lord1Egypt/atum/internal/adapter/simulation"
	"github.com/Lord1Egypt/atum/internal/budget"
	"github.com/Lord1Egypt/atum/internal/config"
	"github.com/Lord1Egypt/atum/internal/provider"
	"github.com/Lord1Egypt/atum/internal/risk"
)

type settled struct {
	outcome budget.Outcome
	usage   budget.Usage
	bound   budget.Bound
}

// recMeter records reservations and settlements; refuseAfter > 0 refuses
// that reservation and later ones.
type recMeter struct {
	mu          sync.Mutex
	reserved    int
	refuseAfter int
	settles     []settled
}

func (m *recMeter) Reserve(_ context.Context, b budget.Bound) (budget.Ticket, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.reserved++
	if m.refuseAfter > 0 && m.reserved >= m.refuseAfter {
		return nil, budget.ErrExhausted
	}
	return &recTicket{m: m, b: b}, nil
}

type recTicket struct {
	m *recMeter
	b budget.Bound
}

func (t *recTicket) Settle(o budget.Outcome, u budget.Usage) error {
	t.m.mu.Lock()
	defer t.m.mu.Unlock()
	t.m.settles = append(t.m.settles, settled{o, u, t.b})
	return nil
}

func budgetAgent(t *testing.T, proto provider.Protocol, url string, maxTokens int) *Agent {
	t.Helper()
	t.Setenv("BUDGET_KEY", "k")
	cfg, _ := config.Load("")
	cfg.Providers = []provider.Spec{{ID: "p", Protocol: proto, BaseURL: url, APIKeyEnv: "BUDGET_KEY"}}
	cfg.Agent.Model.Primary = "p/m"
	cfg.Agent.Model.MaxTokens = maxTokens
	sim := simulation.New("paper", 1000)
	return New(cfg, map[string]adapter.TradingAdapter{"paper": sim}, risk.NewEngine(risk.DefaultLimits()), nil, nil, nil)
}

// Three Chat Completions turns (two tool iterations then a final answer):
// a reservation precedes every request, the bound covers the request body
// and the configured max output, and every settlement records known usage.
func TestReserveBeforeEveryProviderRequest(t *testing.T) {
	var n atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch n.Add(1) {
		case 1, 2:
			w.Write([]byte(`{"choices":[{"finish_reason":"tool_calls","message":{"tool_calls":[{"id":"c","type":"function","function":{"name":"get_balances","arguments":"{\"exchange\":\"paper\"}"}}]}}],"usage":{"prompt_tokens":10,"completion_tokens":5}}`))
		default:
			w.Write([]byte(`{"choices":[{"finish_reason":"stop","message":{"content":"done"}}],"usage":{"prompt_tokens":20,"completion_tokens":7}}`))
		}
	}))
	defer srv.Close()
	a := budgetAgent(t, provider.ChatCompletions, srv.URL, 512)
	m := &recMeter{}
	resp, err := a.Run(budget.WithMeter(context.Background(), m), []Message{{Role: "user", Content: "go"}})
	if err != nil {
		t.Fatal(err)
	}
	if m.reserved != 3 || len(m.settles) != 3 || int(n.Load()) != 3 {
		t.Fatalf("reserved %d settled %d requests %d", m.reserved, len(m.settles), n.Load())
	}
	for i, s := range m.settles {
		if s.outcome != budget.Completed || !s.usage.Known || s.bound.OutputTokens != 512 || s.bound.InputTokens <= budget.RequestOverheadTokens {
			t.Fatalf("settle %d: %+v", i, s)
		}
	}
	if resp.Usage.InputTokens != 40 || resp.Usage.OutputTokens != 17 || resp.Usage.Unknown {
		t.Fatalf("usage %+v", resp.Usage)
	}
}

// Missing usage metadata is reported as unknown, not zero, for every
// protocol; present metadata (including zero) is known.
func TestUsageKnownVsMissingAllProtocols(t *testing.T) {
	cases := []struct {
		proto     provider.Protocol
		suffix    string
		withUsage string
		without   string
		wantIn    int64
		wantOut   int64
	}{
		{provider.ChatCompletions, "", `{"choices":[{"finish_reason":"stop","message":{"content":"x"}}],"usage":{"prompt_tokens":0,"completion_tokens":0}}`,
			`{"choices":[{"finish_reason":"stop","message":{"content":"x"}}]}`, 0, 0},
		{provider.Responses, "", `{"output":[{"type":"message","content":[{"type":"output_text","text":"x"}]}],"usage":{"input_tokens":3,"output_tokens":4}}`,
			`{"output":[{"type":"message","content":[{"type":"output_text","text":"x"}]}]}`, 3, 4},
		{provider.Anthropic, "", `{"content":[{"type":"text","text":"x"}],"stop_reason":"end_turn","usage":{"input_tokens":5,"output_tokens":6,"cache_read_input_tokens":2}}`,
			`{"content":[{"type":"text","text":"x"}],"stop_reason":"end_turn"}`, 7, 6},
		{provider.Gemini, "", `{"candidates":[{"content":{"parts":[{"text":"x"}]}}],"usageMetadata":{"promptTokenCount":8,"candidatesTokenCount":1,"thoughtsTokenCount":4}}`,
			`{"candidates":[{"content":{"parts":[{"text":"x"}]}}]}`, 8, 5},
	}
	for _, c := range cases {
		for _, body := range []string{c.withUsage, c.without} {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Write([]byte(body)) }))
			a := budgetAgent(t, c.proto, srv.URL, 64)
			m := &recMeter{}
			resp, err := a.Run(budget.WithMeter(context.Background(), m), []Message{{Role: "user", Content: "go"}})
			srv.Close()
			if err != nil {
				t.Fatalf("%s: %v", c.proto, err)
			}
			if len(m.settles) != 1 {
				t.Fatalf("%s: settles %d", c.proto, len(m.settles))
			}
			u := m.settles[0].usage
			if body == c.withUsage {
				if !u.Known || u.InputTokens != c.wantIn || u.OutputTokens != c.wantOut || resp.Usage.Unknown {
					t.Errorf("%s with usage: %+v", c.proto, u)
				}
			} else if u.Known || !resp.Usage.Unknown {
				t.Errorf("%s without usage must be unknown: %+v", c.proto, u)
			}
		}
	}
}

// The first call's usage is settled even though the second call fails; the
// failed call's reservation is charged (Failed), and the error is returned.
func TestPartialUsageKeptWhenLaterCallFails(t *testing.T) {
	var n atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if n.Add(1) == 1 {
			w.Write([]byte(`{"choices":[{"finish_reason":"tool_calls","message":{"tool_calls":[{"id":"c","type":"function","function":{"name":"get_balances","arguments":"{}"}}]}}],"usage":{"prompt_tokens":11,"completion_tokens":2}}`))
			return
		}
		http.Error(w, "overloaded", http.StatusServiceUnavailable)
	}))
	defer srv.Close()
	a := budgetAgent(t, provider.ChatCompletions, srv.URL, 64)
	m := &recMeter{}
	if _, err := a.Run(budget.WithMeter(context.Background(), m), []Message{{Role: "user", Content: "go"}}); err == nil {
		t.Fatal("the failing call must surface an error")
	}
	if len(m.settles) != 2 || m.settles[0].outcome != budget.Completed || m.settles[0].usage.InputTokens != 11 || m.settles[1].outcome != budget.Failed {
		t.Fatalf("settles %+v", m.settles)
	}
}

func TestExhaustedBudgetSendsNothing(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { hits.Add(1) }))
	defer srv.Close()
	a := budgetAgent(t, provider.ChatCompletions, srv.URL, 64)
	_, err := a.Run(budget.WithMeter(context.Background(), &recMeter{refuseAfter: 1}), []Message{{Role: "user", Content: "go"}})
	if !errors.Is(err, budget.ErrExhausted) || hits.Load() != 0 {
		t.Fatalf("err %v hits %d", err, hits.Load())
	}
	// Without a max output setting there is no upper bound: refuse.
	b := budgetAgent(t, provider.ChatCompletions, srv.URL, 0)
	if _, err := b.Run(budget.WithMeter(context.Background(), &recMeter{}), []Message{{Role: "user", Content: "go"}}); !errors.Is(err, budget.ErrInvalid) || hits.Load() != 0 {
		t.Fatalf("max_tokens 0: err %v hits %d", err, hits.Load())
	}
}

// Malformed model tool arguments are answered with an error and the tool is
// not executed (previously they silently became empty input).
func TestMalformedToolArgumentsNotExecuted(t *testing.T) {
	var n atomic.Int32
	var secondBody string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if n.Add(1) == 1 {
			w.Write([]byte(`{"choices":[{"finish_reason":"tool_calls","message":{"tool_calls":[{"id":"c","type":"function","function":{"name":"place_order","arguments":"{not json"}}]}}],"usage":{"prompt_tokens":1,"completion_tokens":1}}`))
			return
		}
		b, _ := io.ReadAll(r.Body)
		secondBody = string(b)
		w.Write([]byte(`{"choices":[{"finish_reason":"stop","message":{"content":"ok"}}],"usage":{"prompt_tokens":1,"completion_tokens":1}}`))
	}))
	defer srv.Close()
	a := budgetAgent(t, provider.ChatCompletions, srv.URL, 64)
	if _, err := a.Run(metered(), []Message{{Role: "user", Content: "go"}}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(secondBody, "invalid tool arguments") {
		t.Fatalf("model must be told its arguments were invalid: %s", secondBody)
	}
	if !strings.Contains(fmt.Sprint(parseToolArgs([]byte(""))), "map[]") {
		t.Fatal("empty arguments mean no arguments")
	}
}

// metered returns a context with a recording meter, for tests that exercise
// provider protocols rather than budgets (unmetered requests are refused).
func metered() context.Context { return budget.WithMeter(context.Background(), &recMeter{}) }

// With no meter at all, no provider request is sent (R03).
func TestNoUnmeteredProviderPath(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { hits.Add(1) }))
	defer srv.Close()
	a := budgetAgent(t, provider.ChatCompletions, srv.URL, 64)
	if _, err := a.Run(context.Background(), []Message{{Role: "user", Content: "go"}}); !errors.Is(err, budget.ErrUndeterminable) || hits.Load() != 0 {
		t.Fatalf("err %v hits %d", err, hits.Load())
	}
}

// Dashboard chat (no experiment) is charged to the global meter, and an
// experiment request is charged to both (R03).
func TestGlobalMeterChargesChatAndExperiments(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"choices":[{"finish_reason":"stop","message":{"content":"x"}}],"usage":{"prompt_tokens":7,"completion_tokens":3}}`))
	}))
	defer srv.Close()
	a := budgetAgent(t, provider.ChatCompletions, srv.URL, 64)
	db, err := database.Open(filepath.Join(t.TempDir(), "g.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	g, err := budget.NewDailyMeter(db, "global", 100_000, 0)
	if err != nil {
		t.Fatal(err)
	}
	a.SetGlobalMeter(g)
	if _, err := a.Run(context.Background(), []Message{{Role: "user", Content: "chat"}}); err != nil {
		t.Fatal(err)
	}
	exp := &recMeter{}
	if _, err := a.Run(budget.WithMeter(context.Background(), exp), []Message{{Role: "user", Content: "cycle"}}); err != nil {
		t.Fatal(err)
	}
	used, _, _, _ := g.Used(context.Background())
	if used != 20 || len(exp.settles) != 1 {
		t.Fatalf("global used %d, experiment settles %d", used, len(exp.settles))
	}
}

// A request cancelled or timed out mid-flight is charged its full
// reservation: the provider may have billed it (R03).
func TestCancelledRequestChargedInFull(t *testing.T) {
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { <-release }))
	defer srv.Close()
	defer close(release)
	a := budgetAgent(t, provider.ChatCompletions, srv.URL, 64)
	m := &recMeter{}
	ctx, cancel := context.WithTimeout(budget.WithMeter(context.Background(), m), 100*time.Millisecond)
	defer cancel()
	if _, err := a.Run(ctx, []Message{{Role: "user", Content: "go"}}); err == nil {
		t.Fatal("expected a timeout")
	}
	if len(m.settles) != 1 || m.settles[0].outcome != budget.Failed {
		t.Fatalf("settles %+v", m.settles)
	}
}
