package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/Lord1Egypt/atum/internal/backtest"
	"github.com/Lord1Egypt/atum/internal/research"
)

func (s *Server) routeResearch(r chi.Router) {
	r.Post("/research/evaluate", s.handleEvaluate)
}

// handleEvaluate loads candles from a configured exchange and runs the
// train/validation/held-out comparison with baselines.
func (s *Server) handleEvaluate(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Symbol     string     `json:"symbol"`
		Timeframe  string     `json:"timeframe"`
		Days       int        `json:"days"`
		Exchange   string     `json:"exchange"`
		Strategies []string   `json:"strategies"`
		Capital    float64    `json:"capital"`
		Splits     [3]float64 `json:"splits"`
	}
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON body: "+err.Error())
		return
	}
	if req.Symbol == "" || req.Exchange == "" {
		writeError(w, http.StatusBadRequest, "symbol and exchange are required")
		return
	}
	if req.Timeframe == "" {
		req.Timeframe = "1d"
	}
	if req.Days <= 0 || req.Days > maxBacktestDays {
		writeError(w, http.StatusBadRequest, fmt.Sprintf("days must be between 1 and %d", maxBacktestDays))
		return
	}
	if req.Capital == 0 {
		req.Capital = 10000
	}
	if !(req.Capital > 0) || req.Capital > 1e12 {
		writeError(w, http.StatusBadRequest, "capital must be a positive number up to 1e12")
		return
	}
	strats, err := research.Strategies(req.Strategies)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	adp, ok := s.adapters[req.Exchange]
	if !ok {
		writeError(w, http.StatusBadRequest, fmt.Sprintf("unknown exchange %q", req.Exchange))
		return
	}
	now := time.Now().UTC()
	candles, err := backtest.NewDataLoader(nil, adp).LoadCandles(r.Context(), req.Symbol, req.Timeframe, now.AddDate(0, 0, -req.Days), now)
	if err != nil {
		writeError(w, http.StatusBadGateway, "load candles: "+err.Error())
		return
	}
	rep, err := research.Evaluate(r.Context(), research.Config{Symbol: req.Symbol, Timeframe: req.Timeframe, Capital: req.Capital,
		Splits: req.Splits, Costs: research.DefaultCosts(), DatasetSource: "exchange:" + req.Exchange}, candles, strats)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, rep)
}
