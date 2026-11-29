package binance

import (
	"testing"

	"github.com/Lord1Egypt/atum/internal/adapter"
)

// Compile-time interface compliance check.
var _ adapter.TradingAdapter = (*Adapter)(nil)

func TestNew(t *testing.T) {
	a := New("key", "secret")
	if a == nil {
		t.Fatal("expected non-nil adapter")
	}
}

func TestName(t *testing.T) {
	a := New("key", "secret")
	if a.Name() != "binance" {
		t.Fatalf("expected name %q, got %q", "binance", a.Name())
	}
}

func TestCapabilities(t *testing.T) {
	a := New("key", "secret")
	caps := a.Capabilities()

	if caps.Name != "binance" {
		t.Fatalf("expected caps name %q, got %q", "binance", caps.Name)
	}
	if !caps.WebSocket {
		t.Fatal("expected WebSocket to be true")
	}
	if !caps.Margin {
		t.Fatal("expected Margin to be true")
	}
	if !caps.Futures {
		t.Fatal("expected Futures to be true")
	}
	if len(caps.OrderTypes) != 3 {
		t.Fatalf("expected 3 order types, got %d", len(caps.OrderTypes))
	}
}

// A kline field that does not parse is an error, not a zero price.
func TestParseKlinesRejectsBadFields(t *testing.T) {
	ok := `[[1700000000000,"1.0","2.0","0.5","1.5","10"]]`
	c, err := parseKlines([]byte(ok))
	if err != nil || len(c) != 1 || c[0].High != 2 || c[0].Timestamp.UnixMilli() != 1700000000000 {
		t.Fatalf("%+v %v", c, err)
	}
	for _, bad := range []string{
		`[[1700000000000,"x","2.0","0.5","1.5","10"]]`,
		`[[1700000000000,1.0,"2.0","0.5","1.5","10"]]`,
		`[["t","1.0","2.0","0.5","1.5","10"]]`,
	} {
		if _, err := parseKlines([]byte(bad)); err == nil {
			t.Errorf("accepted %s", bad)
		}
	}
}
