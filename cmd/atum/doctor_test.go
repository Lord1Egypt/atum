package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Lord1Egypt/atum/internal/database"
	"github.com/Lord1Egypt/atum/internal/ledger"
)

func writeConfig(t *testing.T, dir, extra string) {
	t.Helper()
	cfg := "server: {host: 127.0.0.1, port: 9090}\ndatabase: {path: " + filepath.Join(dir, "atum.db") + "}\n" +
		"agent: {watchlist: [BTC/USDT], sub_agents: [], model: {primary: mock/fixture-agent}}\n" + extra
	p := filepath.Join(dir, "atum.yaml")
	if err := os.WriteFile(p, []byte(cfg), 0o600); err != nil {
		t.Fatal(err)
	}
	old := configPath
	configPath = p
	t.Cleanup(func() { configPath = old })
	t.Setenv("ATUM_AUTH_TOKEN", "")
	t.Setenv("ATUM_AUTH_SECRET_FILE", "")
}

func statusOf(results []checkResult, name string) checkResult {
	for _, r := range results {
		if r.name == name {
			return r
		}
	}
	return checkResult{}
}

func TestDoctorFreshInstallReady(t *testing.T) {
	dir := t.TempDir()
	writeConfig(t, dir, "virtual: {enabled: true, quote_source: synthetic}\n")
	results, overall := runDoctor()
	if overall != checkReady {
		t.Fatalf("overall %s: %+v", overall, results)
	}
	if _, err := os.Stat(filepath.Join(dir, "atum.db")); !os.IsNotExist(err) {
		t.Fatal("doctor must not create the database")
	}
	if !strings.Contains(statusOf(results, "quotes").detail, "not market data") {
		t.Fatalf("synthetic quotes must be labeled: %+v", statusOf(results, "quotes"))
	}
}

func TestDoctorFindsProblems(t *testing.T) {
	dir := t.TempDir()
	writeConfig(t, dir, "virtual: {enabled: true, quote_source: nowhere}\nmcp: {servers: [{name: broker, command: x, enabled: true, allow_tools: [get_quote, place_order]}]}\n")
	os.WriteFile(filepath.Join(dir, "auth_token"), []byte(strings.Repeat("a", 64)), 0o644)

	db, err := database.Open(filepath.Join(dir, "atum.db"))
	if err != nil {
		t.Fatal(err)
	}
	store, _ := ledger.NewStore(db)
	a, _ := store.CreateAccount(context.Background(), "paper", "USDT", 100, 0)
	db.Exec(`UPDATE virtual_balances SET amount = 999 WHERE account_id = ?`, a.ID)
	db.Close()

	results, overall := runDoctor()
	if overall != checkBlocked {
		t.Fatalf("overall %s", overall)
	}
	for name, want := range map[string]string{
		"quotes": checkBlocked, "ledger": checkBlocked, "api token": checkDegraded, "mcp broker": checkDegraded, "database": checkReady,
	} {
		if got := statusOf(results, name); got.status != want {
			t.Errorf("%s: %s (%s), want %s", name, got.status, got.detail, want)
		}
	}
	if !strings.Contains(statusOf(results, "mcp broker").detail, "place_order") {
		t.Errorf("mcp detail should name the refused tool")
	}
}
