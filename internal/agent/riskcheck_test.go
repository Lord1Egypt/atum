package agent

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/Lord1Egypt/atum/internal/adapter"
	"github.com/Lord1Egypt/atum/internal/adapter/simulation"
	"github.com/Lord1Egypt/atum/internal/config"
	"github.com/Lord1Egypt/atum/internal/risk"
)

type losingVenue struct{ *simulation.SimAdapter }

func (losingVenue) RealizedPnLOnDay(context.Context, time.Time) (float64, error) { return -900, nil }

// risk_check must use the execution gateway's evaluation: with a 9% daily
// loss it may not report an order as allowed that place_order rejects (R02).
func TestRiskCheckMatchesExecution(t *testing.T) {
	sim := simulation.New("paper", 10000)
	sim.SetPrice("BTC/USDT", 100)
	cfg, _ := config.Load("")
	ag := New(cfg, map[string]adapter.TradingAdapter{"paper": losingVenue{sim}}, risk.NewEngine(risk.DefaultLimits()), nil, nil, nil)
	in := map[string]any{"exchange": "paper", "symbol": "BTC/USDT", "side": "buy", "size": 1.0, "price": 100.0}
	rc := ag.tools.Execute(context.Background(), ToolCall{Name: "risk_check", Input: in})
	po := ag.tools.Execute(context.Background(), ToolCall{ID: "x", Name: "place_order", Input: in})
	if !po.IsError {
		t.Fatalf("place_order must reject after a 9%% daily loss: %s", po.Content)
	}
	if strings.Contains(rc.Content, `"allowed":true`) {
		t.Fatalf("risk_check approved what execution rejects: %s", rc.Content)
	}
}
