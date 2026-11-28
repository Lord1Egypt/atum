package api

import (
	"context"
	"encoding/csv"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Lord1Egypt/atum/internal/config"
	"github.com/Lord1Egypt/atum/internal/database"
	"github.com/Lord1Egypt/atum/internal/engine"
	"github.com/Lord1Egypt/atum/internal/ledger"
)

func TestAccountsAPI(t *testing.T) {
	db, err := database.Open(filepath.Join(t.TempDir(), "a.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	store, err := ledger.NewStore(db)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	acct, _ := store.CreateAccount(ctx, "paper", "USDT", 1_000_000_000_000, 100_000) // 10000 USDT, fee 0.001
	if _, _, err := store.Fill(ctx, ledger.FillRequest{AccountID: acct.ID, ClientOrderID: "=HYPERLINK(\"x\")", Symbol: "BTC/USDT",
		Side: ledger.Buy, Quantity: 10_000_000, Price: 6_000_000_000_000, QuoteTime: time.Now()}); err != nil {
		t.Fatal(err)
	}
	cfg, _ := config.Load("")
	cfg.Server.AuthToken = testToken
	srv := NewServer(cfg, engine.NewEventBus(), nil, nil, nil, nil, db)
	srv.SetLedger(store)

	w := send(srv, "GET", "/api/v1/accounts", "")
	var list []map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &list); err != nil || len(list) != 1 {
		t.Fatalf("list: %d %s", w.Code, w.Body.String())
	}
	a := list[0]
	bals := a["balances"].([]any)
	if a["reconciled"] != true || a["fictional"] != true || len(bals) != 2 {
		t.Fatalf("account view %v", a)
	}
	cash := bals[0].(map[string]any)
	if cash["asset"] != "USDT" || cash["amount"] != "3994" {
		t.Fatalf("exact cash expected 3994 (10000 - 6000 - 6 fee), got %v", cash)
	}

	w = send(srv, "GET", "/api/v1/accounts/"+acct.ID+"/orders?format=csv", "")
	if w.Code != 200 || !strings.HasPrefix(w.Header().Get("Content-Type"), "text/csv") {
		t.Fatalf("csv: %d %s", w.Code, w.Header().Get("Content-Type"))
	}
	rows, err := csv.NewReader(strings.NewReader(w.Body.String())).ReadAll()
	if err != nil || len(rows) != 2 {
		t.Fatalf("csv rows: %v %v", rows, err)
	}
	if rows[1][1] != `'=HYPERLINK("x")` || rows[1][5] != "0.1" || rows[1][6] != "60000" || rows[1][7] != "6" {
		t.Fatalf("csv row %v", rows[1])
	}

	if w := send(srv, "GET", "/api/v1/accounts/missing/orders", ""); w.Code != http.StatusNotFound {
		t.Fatalf("missing account: %d", w.Code)
	}
	req := httptest.NewRequest("GET", "/api/v1/accounts", nil)
	rec := httptest.NewRecorder()
	srv.Router().ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("accounts must require a token: %d", rec.Code)
	}

	// A tampered balance is reported, not hidden.
	db.Exec(`UPDATE virtual_balances SET amount = amount + 1 WHERE asset = 'USDT'`)
	w = send(srv, "GET", "/api/v1/accounts", "")
	json.Unmarshal(w.Body.Bytes(), &list)
	if list[0]["reconciled"] != false || list[0]["reconcile_error"] == nil {
		t.Fatalf("tampering not surfaced: %v", list[0])
	}
}
