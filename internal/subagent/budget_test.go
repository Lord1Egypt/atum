package subagent

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sync/atomic"
	"testing"

	"github.com/Lord1Egypt/atum/internal/budget"
	"github.com/Lord1Egypt/atum/internal/database"
	"github.com/Lord1Egypt/atum/internal/provider"
)

func meteredCaller(t *testing.T, body string, max int64) (*LLMCaller, *budget.DailyMeter, *atomic.Int32) {
	t.Helper()
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	prov, err := provider.New(provider.Spec{ID: "x", Protocol: provider.ChatCompletions, BaseURL: srv.URL}, "k")
	if err != nil {
		t.Fatal(err)
	}
	db, err := database.Open(filepath.Join(t.TempDir(), "b.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	m, err := budget.NewDailyMeter(db, "sub-agents", max, 0)
	if err != nil {
		t.Fatal(err)
	}
	c := NewLLMCallerFromProvider(prov, "m", 100)
	c.Meter = m
	return c, m, &hits
}

// Sub-agent inference was unmetered (A01): it now refuses without a meter,
// charges actual usage, and stops before a request that would not fit.
func TestSubAgentCallsAreBudgeted(t *testing.T) {
	ok := `{"choices":[{"message":{"content":"x"}}],"usage":{"prompt_tokens":40,"completion_tokens":10}}`
	c, m, hits := meteredCaller(t, ok, 700)
	for i := 0; i < 10; i++ {
		c.Call(context.Background(), "s", "u")
	}
	used, reserved, _, _ := m.Used(context.Background())
	// Each request reserves body bytes + 256 + 100 output; used never
	// exceeds the cap and the refused request is never sent.
	if used > 700 || reserved != 0 || int(hits.Load())*50 != int(used) || hits.Load() == 10 {
		t.Fatalf("used %d reserved %d hits %d", used, reserved, hits.Load())
	}
	c.Meter = nil
	if _, err := c.Call(context.Background(), "s", "u"); !errors.Is(err, budget.ErrUndeterminable) {
		t.Fatalf("unmetered call must be refused: %v", err)
	}
}

func TestSubAgentMissingUsageBlocks(t *testing.T) {
	c, m, hits := meteredCaller(t, `{"choices":[{"message":{"content":"x"}}]}`, 100000)
	c.Call(context.Background(), "s", "u")
	if _, err := c.Call(context.Background(), "s", "u"); !errors.Is(err, budget.ErrUndeterminable) || hits.Load() != 1 {
		t.Fatalf("missing usage must block further calls: %v hits %d", err, hits.Load())
	}
	used, _, blocked, _ := m.Used(context.Background())
	if !blocked || used == 0 {
		t.Fatalf("reservation must be charged: used %d blocked %v", used, blocked)
	}
}
