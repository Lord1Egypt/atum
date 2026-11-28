package api

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"

	"github.com/Lord1Egypt/atum/internal/adapter"
	"github.com/Lord1Egypt/atum/internal/adapter/simulation"
	"github.com/Lord1Egypt/atum/internal/config"
	"github.com/Lord1Egypt/atum/internal/database"
	"github.com/Lord1Egypt/atum/internal/engine"
	"github.com/Lord1Egypt/atum/internal/execution"
	"github.com/Lord1Egypt/atum/internal/experiment"
	"github.com/Lord1Egypt/atum/internal/risk"
)

func TestExperimentAPILifecycle(t *testing.T) {
	db, err := database.Open(filepath.Join(t.TempDir(), "e.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	sim := simulation.New("paper", 10000)
	sim.SetPrice("BTC/USDT", 50000)
	adapters := map[string]adapter.TradingAdapter{"paper": sim}
	cfg, _ := config.Load("")
	cfg.Server.AuthToken = testToken
	cfg.Agent.Model.Primary = "mock/fixture-agent"
	cfg.Agent.Watchlist = []string{"BTC/USDT"}
	srv := NewServer(cfg, engine.NewEventBus(), nil, nil, adapters, risk.NewEngine(risk.DefaultLimits()), db)
	m, err := experiment.NewManager(db, srv.Agent(), func(n string) bool { a, ok := adapters[n]; return ok && execution.IsVirtual(a) }, 2)
	if err != nil {
		t.Fatal(err)
	}
	defer m.Shutdown()
	srv.SetExperimentManager(m)

	call := func(method, path string, body any) (int, map[string]any, []map[string]any) {
		var buf bytes.Buffer
		if body != nil {
			json.NewEncoder(&buf).Encode(body)
		}
		req := httptest.NewRequest(method, path, &buf)
		req.Header.Set("Authorization", "Bearer "+testToken)
		w := httptest.NewRecorder()
		srv.Router().ServeHTTP(w, req)
		var obj map[string]any
		var arr []map[string]any
		json.Unmarshal(w.Body.Bytes(), &obj)
		json.Unmarshal(w.Body.Bytes(), &arr)
		return w.Code, obj, arr
	}

	if code, _, _ := call("POST", "/api/v1/experiments", map[string]any{"name": "x", "objective": "y", "venue": "binance", "symbols": []string{"BTC/USDT"}}); code != 400 {
		t.Fatalf("non-virtual venue: %d", code)
	}
	if code, _, _ := call("POST", "/api/v1/experiments", map[string]any{"name": "x", "objective": "y", "venue": "paper", "symbols": []string{"BTC/USDT"}, "risk_override": true}); code != 400 {
		t.Fatalf("unknown fields must be rejected: %d", code)
	}
	code, e, _ := call("POST", "/api/v1/experiments", map[string]any{
		"name": "demo", "objective": "find opportunities", "venue": "paper", "symbols": []string{"BTC/USDT"},
		"interval_seconds": 5, "max_cycles": 10, "max_minutes": 5,
	})
	if code != 201 {
		t.Fatalf("create: %d %v", code, e)
	}
	id := e["id"].(string)
	if code, e, _ := call("POST", "/api/v1/experiments/"+id+"/start", nil); code != 200 || e["status"] != "running" {
		t.Fatalf("start: %d %v", code, e)
	}
	// The first cycle runs immediately, with no chat message.
	var cycle map[string]any
	for i := 0; i < 200 && cycle == nil; i++ {
		_, _, events := call("GET", "/api/v1/experiments/"+id+"/events", nil)
		for _, ev := range events {
			if ev["kind"] == "cycle" {
				cycle = ev
			}
		}
		time.Sleep(10 * time.Millisecond)
	}
	if cycle == nil || cycle["model"] != "mock/fixture-agent" {
		t.Fatalf("no autonomous cycle recorded: %v", cycle)
	}
	if code, e, _ := call("POST", "/api/v1/experiments/"+id+"/stop", nil); code != 200 || e["status"] != "stopped" {
		t.Fatalf("stop: %d %v", code, e)
	}
	if code, _, _ := call("POST", "/api/v1/experiments/"+id+"/start", nil); code != 409 {
		t.Fatalf("restart after stop must conflict: %d", code)
	}
	if code, _, _ := call("GET", "/api/v1/experiments/nope", nil); code != 404 {
		t.Fatalf("unknown id: %d", code)
	}
	req := httptest.NewRequest("GET", "/api/v1/experiments", nil)
	w := httptest.NewRecorder()
	srv.Router().ServeHTTP(w, req)
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("experiments must require a token: %d", w.Code)
	}
}
