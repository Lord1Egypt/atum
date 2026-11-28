package main

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/Lord1Egypt/atum/internal/adapter"
	"github.com/Lord1Egypt/atum/internal/config"
	"github.com/Lord1Egypt/atum/internal/database"
)

func TestOpenVirtualVenuesMultiAccount(t *testing.T) {
	path := filepath.Join(t.TempDir(), "a.db")
	db, err := database.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	cfg, _ := config.Load("")
	vc := cfg.Virtual
	vc.QuoteSource = "synthetic"
	vc.Accounts = []config.VirtualAccount{{Name: "agent-01"}, {Name: "agent-02", InitialBalance: "500"}, {Name: "agent-03", QuoteAsset: "USDT"}}

	venues, store, err := openVirtualVenues(db, vc, map[string]adapter.TradingAdapter{})
	if err != nil || len(venues) != 3 {
		t.Fatalf("%v %d", err, len(venues))
	}
	ctx := context.Background()
	b2, _ := venues[1].GetBalances(ctx)
	if len(b2) != 1 || b2[0].Total != 500 {
		t.Fatalf("agent-02 balance %+v", b2)
	}
	if _, err := venues[0].PlaceOrder(ctx, adapter.Order{Symbol: "BTC/USDT", Side: adapter.SideBuy, Type: adapter.OrderTypeMarket, Size: 0.01}); err != nil {
		t.Fatal(err)
	}
	if p, _ := venues[2].GetPositions(ctx); len(p) != 0 {
		t.Fatalf("accounts must be isolated: %+v", p)
	}

	vc.Accounts[1].InitialBalance = "999999"
	again, _, err := openVirtualVenues(db, vc, map[string]adapter.TradingAdapter{})
	if err != nil {
		t.Fatal(err)
	}
	if b, _ := again[1].GetBalances(ctx); b[0].Total != 500 {
		t.Fatalf("reopen must not reset an existing account: %+v", b)
	}
	if accts, _ := store.Accounts(ctx); len(accts) != 3 {
		t.Fatalf("accounts %d", len(accts))
	}

	for _, bad := range [][]config.VirtualAccount{
		{{Name: "../x"}}, {{Name: "a b"}}, {{Name: "dup"}, {Name: "dup"}}, {{Name: ""}},
	} {
		vc.Accounts = bad
		if _, _, err := openVirtualVenues(db, vc, map[string]adapter.TradingAdapter{}); err == nil {
			t.Errorf("%+v must be rejected", bad)
		}
	}
	vc.Accounts = []config.VirtualAccount{{Name: "binance"}}
	if _, _, err := openVirtualVenues(db, vc, map[string]adapter.TradingAdapter{"binance": nil}); err == nil {
		t.Error("a name colliding with an exchange must be rejected")
	}
}
