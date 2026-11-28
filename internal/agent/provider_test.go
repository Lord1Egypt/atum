package agent

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/Lord1Egypt/atum/internal/adapter"
	"github.com/Lord1Egypt/atum/internal/adapter/simulation"
	"github.com/Lord1Egypt/atum/internal/config"
	"github.com/Lord1Egypt/atum/internal/provider"
	"github.com/Lord1Egypt/atum/internal/risk"
)

// A configured OpenAI-compatible provider performs a real tool-call round
// trip with its own headers and a stable session header, no code changes.
func TestCustomChatCompletionsProviderToolRoundTrip(t *testing.T) {
	var mu sync.Mutex
	var sessions []string
	calls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		calls++
		if r.URL.Path != "/v1/chat/completions" || r.Header.Get("Authorization") != "Bearer test-key" || r.Header.Get("X-Org") != "atum" {
			http.Error(w, "bad request shape: "+r.URL.Path, 400)
			return
		}
		sessions = append(sessions, r.Header.Get("x-session"))
		var body struct {
			Model    string           `json:"model"`
			Messages []map[string]any `json:"messages"`
		}
		json.NewDecoder(r.Body).Decode(&body)
		w.Header().Set("Content-Type", "application/json")
		if calls == 1 {
			w.Write([]byte(`{"model":"` + body.Model + `","choices":[{"finish_reason":"tool_calls","message":{"content":"","tool_calls":[{"id":"call_1","type":"function","function":{"name":"get_balances","arguments":"{\"exchange\":\"paper\"}"}}]}}],"usage":{"prompt_tokens":10,"completion_tokens":5}}`))
			return
		}
		last := body.Messages[len(body.Messages)-1]
		if last["role"] != "tool" || last["tool_call_id"] != "call_1" || !strings.Contains(last["content"].(string), "10000") {
			http.Error(w, "tool result missing", 400)
			return
		}
		w.Write([]byte(`{"model":"` + body.Model + `","choices":[{"finish_reason":"stop","message":{"content":"Balance is 10000 USDT."}}],"usage":{"prompt_tokens":20,"completion_tokens":6}}`))
	}))
	defer srv.Close()

	t.Setenv("CUSTOM_LLM_KEY", "test-key")
	cfg, _ := config.Load("")
	cfg.Providers = []provider.Spec{{ID: "custom", Protocol: provider.ChatCompletions, BaseURL: srv.URL + "/v1",
		APIKeyEnv: "CUSTOM_LLM_KEY", Headers: map[string]string{"X-Org": "atum"}, SessionHeader: "x-session"}}
	cfg.Agent.Model.Primary = "custom/small-model-1"
	sim := simulation.New("paper", 10000)
	a := New(cfg, map[string]adapter.TradingAdapter{"paper": sim}, risk.NewEngine(risk.DefaultLimits()), nil, nil, nil)

	resp, err := a.Run(context.Background(), []Message{{Role: "user", Content: "balance?"}})
	if err != nil {
		t.Fatal(err)
	}
	if resp.Content != "Balance is 10000 USDT." || resp.Model != "small-model-1" || len(resp.ToolsUsed) != 1 {
		t.Fatalf("unexpected response %+v", resp)
	}
	if resp.Usage.InputTokens != 30 || resp.Usage.OutputTokens != 11 {
		t.Fatalf("usage %+v", resp.Usage)
	}
	if len(sessions) != 2 || sessions[0] == "" || sessions[0] != sessions[1] {
		t.Fatalf("session header must be stable and present: %v", sessions)
	}
}

func TestAgentRejectsImplicitOpenRouter(t *testing.T) {
	t.Setenv("OPENROUTER_API_KEY", "sk-or")
	cfg, _ := config.Load("")
	cfg.Agent.Model.Primary = "openrouter/some/model"
	a := New(cfg, nil, nil, nil, nil, nil)
	if _, err := a.Run(context.Background(), []Message{{Role: "user", Content: "x"}}); err == nil || !strings.Contains(err.Error(), "not built in") {
		t.Fatalf("expected explicit refusal, got %v", err)
	}
}

func TestGeminiKeyNotInURL(t *testing.T) {
	var rawQuery, header string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rawQuery, header = r.URL.RawQuery, r.Header.Get("x-goog-api-key")
		w.Write([]byte(`{"candidates":[{"content":{"parts":[{"text":"ok"}]}}]}`))
	}))
	defer srv.Close()
	t.Setenv("G_KEY", "g-secret")
	cfg, _ := config.Load("")
	cfg.Providers = []provider.Spec{{ID: "google", Protocol: provider.Gemini, BaseURL: srv.URL + "/v1beta", APIKeyEnv: "G_KEY"}}
	cfg.Agent.Model.Primary = "google/gemini-x"
	a := New(cfg, nil, nil, nil, nil, nil)
	if _, err := a.Run(context.Background(), []Message{{Role: "user", Content: "x"}}); err != nil {
		t.Fatal(err)
	}
	if rawQuery != "" || header != "g-secret" {
		t.Fatalf("key must be in header only: query=%q header=%q", rawQuery, header)
	}
}
