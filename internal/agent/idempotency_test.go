package agent

import (
	"context"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Lord1Egypt/atum/internal/adapter"
	"github.com/Lord1Egypt/atum/internal/config"
	"github.com/Lord1Egypt/atum/internal/database"
	"github.com/Lord1Egypt/atum/internal/ledger"
	"github.com/Lord1Egypt/atum/internal/provider"
	"github.com/Lord1Egypt/atum/internal/risk"
)

// Gemini function calls have no IDs. Two runs that each place the same order
// must produce two fills, not one fill replayed under a shared key (A10).
func TestGeminiOrdersAcrossRunsAreDistinct(t *testing.T) {
	var n atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if n.Add(1)%2 == 1 {
			w.Write([]byte(`{"candidates":[{"content":{"parts":[{"functionCall":{"name":"place_order","args":{"exchange":"paper","symbol":"BTC/USDT","side":"BUY","type":"MARKET","size":0.001}}}]}}],"usageMetadata":{"promptTokenCount":1,"candidatesTokenCount":1}}`))
			return
		}
		w.Write([]byte(`{"candidates":[{"content":{"parts":[{"text":"done"}]}}],"usageMetadata":{"promptTokenCount":1,"candidatesTokenCount":1}}`))
	}))
	defer srv.Close()
	t.Setenv("GEMINI_TEST_KEY", "k")
	cfg, _ := config.Load("")
	cfg.Providers = []provider.Spec{{ID: "g", Protocol: provider.Gemini, BaseURL: srv.URL, APIKeyEnv: "GEMINI_TEST_KEY"}}
	cfg.Agent.Model.Primary = "g/m"
	db, err := database.Open(filepath.Join(t.TempDir(), "l.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	store, err := ledger.NewStore(db)
	if err != nil {
		t.Fatal(err)
	}
	acct, err := store.CreateAccount(context.Background(), "paper", "USDT", ledger.Units(10000*1e8), 0)
	if err != nil {
		t.Fatal(err)
	}
	quotes := ledger.NewStaticQuotes()
	quotes.Set("BTC/USDT", 50000, 50000, time.Now())
	sim := ledger.NewVenue(store, acct, quotes)
	ag := New(cfg, map[string]adapter.TradingAdapter{"paper": sim}, risk.NewEngine(risk.DefaultLimits()), nil, nil, nil)
	for i := 0; i < 2; i++ {
		if _, err := ag.Run(context.Background(), []Message{{Role: "user", Content: "buy"}}); err != nil {
			t.Fatal(err)
		}
	}
	pos, _ := sim.GetPositions(context.Background())
	if len(pos) != 1 || pos[0].Size < 0.00199 {
		t.Fatalf("two runs must fill twice: %+v", pos)
	}
}
