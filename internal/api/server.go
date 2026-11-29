// internal/api/server.go
package api

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"os"
	"strconv"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"
	"github.com/go-chi/cors"

	"github.com/Lord1Egypt/atum/internal/adapter"
	"github.com/Lord1Egypt/atum/internal/agent"
	"github.com/Lord1Egypt/atum/internal/backtest"
	"github.com/Lord1Egypt/atum/internal/config"
	"github.com/Lord1Egypt/atum/internal/engine"
	"github.com/Lord1Egypt/atum/internal/experiment"
	"github.com/Lord1Egypt/atum/internal/ledger"
	"github.com/Lord1Egypt/atum/internal/mcp"
	"github.com/Lord1Egypt/atum/internal/memory"
	"github.com/Lord1Egypt/atum/internal/risk"
	"github.com/Lord1Egypt/atum/internal/security"
	"github.com/Lord1Egypt/atum/internal/subagent"
)

type Server struct {
	router      chi.Router
	cfg         *config.Config
	bus         *engine.EventBus
	hub         *Hub
	memory      *memory.Store
	audit       *security.AuditLog
	adapters    map[string]adapter.TradingAdapter
	agentMgr    *subagent.AgentManager
	ag          *agent.Agent
	experiments *experiment.Manager
	ledger      *ledger.Store
}

// Agent returns the chat agent, which also runs experiment cycles.
func (s *Server) Agent() *agent.Agent { return s.ag }

// SetAgentManager sets the sub-agent manager for agent status endpoints.
func (s *Server) SetAgentManager(mgr *subagent.AgentManager) {
	s.agentMgr = mgr
}

// SetAlertService connects the alert service to the agent's tools.
func (s *Server) SetAlertService(svc interface{}) {
	if as, ok := svc.(agent.AlertService); ok {
		s.ag.SetAlertService(as)
	}
}

func NewServer(cfg *config.Config, bus *engine.EventBus, mem *memory.Store, audit *security.AuditLog, adapters map[string]adapter.TradingAdapter, riskEngine *risk.Engine, db *sql.DB) *Server {
	s := &Server{
		cfg:      cfg,
		bus:      bus,
		memory:   mem,
		audit:    audit,
		adapters: adapters,
	}

	r := chi.NewRouter()
	r.Use(requestLogger)
	r.Use(securityHeaders)
	r.Use(middleware.Recoverer)
	r.Use(middleware.Timeout(120 * time.Second))
	r.Use(cors.Handler(cors.Options{
		AllowedOrigins: cfg.Server.AllowedOrigins,
		AllowedMethods: []string{"GET", "POST", "PUT", "DELETE"},
		AllowedHeaders: []string{"Content-Type", "Authorization"},
	}))
	// Origin checks and auth apply to the API and WebSocket routes. Static
	// dashboard assets carry no data and are requested with an Origin header
	// (module scripts), so they must not be filtered.
	originCheck := rejectForeignOrigins(cfg.Server.AllowedOrigins)
	tickets := newTicketStore()
	tokenCheck := requireToken(cfg.Server.AuthToken, tickets)
	auth := func(next http.Handler) http.Handler { return originCheck(tokenCheck(next)) }

	ag := agent.New(cfg, adapters, riskEngine, mem, bus, db)

	// Connect external MCP servers to agent
	if len(cfg.MCP.Servers) > 0 {
		mcpManager := mcp.NewClientManager()
		mcpManager.SetAudit(func(server, tool string, argBytes, resultBytes int, d time.Duration, callErr error) {
			details := map[string]any{"server": server, "tool": tool, "arg_bytes": argBytes, "result_bytes": resultBytes,
				"duration_ms": d.Milliseconds(), "ok": callErr == nil}
			if callErr != nil {
				details["error"] = callErr.Error()
			}
			if audit != nil {
				if err := audit.Log("agent", "mcp.call", details, ""); err != nil {
					log.Printf("audit log write failed for MCP call %s/%s: %v", server, tool, err)
				}
			}
		})
		for _, srv := range cfg.MCP.Servers {
			if !srv.Enabled {
				continue
			}
			if err := mcpServerAllowed(srv); err != nil {
				fmt.Printf("MCP server %s: not connected: %v\n", srv.Name, err)
				continue
			}
			var client mcp.Conn
			timeout := time.Duration(srv.TimeoutSeconds) * time.Second
			if srv.URL != "" {
				token := ""
				if srv.AuthTokenEnv != "" {
					token = os.Getenv(srv.AuthTokenEnv)
				}
				hc, err := mcp.NewHTTPClient(srv.Name, srv.URL, token, srv.Headers, timeout)
				if err != nil {
					fmt.Printf("MCP server %s: %v\n", srv.Name, err)
					continue
				}
				client = hc
			} else {
				sc := mcp.NewClient(srv.Name, srv.Command, srv.Args, srv.Env)
				sc.SetTimeout(timeout)
				client = sc
			}
			if err := mcpManager.AddWithPolicy(client, mcp.Policy{Allow: srv.AllowTools}); err != nil {
				fmt.Printf("MCP server %s: failed to connect: %v\n", srv.Name, err)
				continue
			}
			fmt.Printf("MCP server %s: connected\n", srv.Name)
		}
		if mcpManager.ServerCount() > 0 {
			ag.SetMCPBridge(agent.NewMCPBridge(mcpManager))
		}
	}

	s.ag = ag

	llm := NewLLMHandler(ag)

	// WebSocket hub for real-time data
	hub := NewHubWithOrigins(cfg.Server.AllowedOrigins)
	go hub.Run()
	hub.SubscribeToEvents(bus, []string{
		"market.*",
		"trade.*",
		"risk.*",
		"system.*",
		"price.*",     // live price updates
		"agent.*",     // sub-agent insights
		"portfolio.*", // portfolio changes
		"backtest.*",  // backtest progress & results
		"alert.*",     // alert triggers
	})
	s.hub = hub

	r.Route("/api/v1", func(r chi.Router) {
		r.Use(auth)
		r.Get("/system/health", s.handleHealth)
		r.Get("/system/version", s.handleVersion)
		r.Post("/chat", llm.HandleChat)

		// Portfolio (aggregated across all exchanges)
		r.Get("/portfolio", s.handleGetPortfolio)

		// Exchange data
		r.Get("/price", s.handleGetPrice)
		r.Get("/candles", s.handleGetCandles)
		r.Get("/orderbook", s.handleGetOrderBook)
		r.Get("/balances", s.handleGetBalances)
		r.Get("/positions", s.handleGetPositions)
		r.Get("/exchanges", s.handleListExchanges)

		// Backtesting
		r.Post("/backtest", s.handleBacktest)

		// Sub-agent management
		r.Get("/agents", s.handleListAgents)
		r.Get("/agents/events", s.handleAgentEvents)

		// Autonomous experiments
		s.routeExperiments(r)

		// Single-use WebSocket tickets (the token never goes in a URL)
		r.Post("/auth/ws-ticket", tickets.handleIssue)

		// Fictional accounts (read-only)
		s.routeAccounts(r)

		// Strategy evaluation (train/validation/held-out with baselines)
		s.routeResearch(r)
	})

	// WebSocket endpoint
	r.With(auth).Get("/ws", hub.HandleWebSocket)

	// Built dashboard, when configured. Unknown /api paths stay 404 JSON.
	r.With(auth).Handle("/api/*", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusNotFound)
		w.Write([]byte(`{"error":"not found"}`))
	}))
	if cfg.Server.StaticDir != "" {
		r.Handle("/*", staticHandler(cfg.Server.StaticDir))
	}

	s.router = r
	return s
}

// mcpServerAllowed connects an external MCP server only if the operator
// attested provider-enforced read-only credentials and allowlisted tools.
func mcpServerAllowed(e config.MCPServerEntry) error {
	if !e.AttestReadOnly {
		return fmt.Errorf("attest_read_only is not set: an external server is connected only when its credentials are read-only on the provider side")
	}
	if len(e.AllowTools) == 0 {
		return fmt.Errorf("allow_tools is empty: no tool would be exposed")
	}
	return nil
}

func (s *Server) Router() chi.Router {
	return s.router
}

func (s *Server) Start(ctx context.Context, addr string) error {
	// ReadHeaderTimeout bounds slow-header (Slowloris) connections. No
	// overall read/write timeout: chat responses and the WebSocket are long.
	srv := &http.Server{
		Addr:              addr,
		Handler:           s.router,
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       120 * time.Second,
		MaxHeaderBytes:    64 << 10,
	}

	go func() {
		<-ctx.Done()
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		srv.Shutdown(shutdownCtx)
	}()

	fmt.Printf("API server listening on %s\n", addr)
	return srv.ListenAndServe()
}

func (s *Server) handleListAgents(w http.ResponseWriter, r *http.Request) {
	if s.agentMgr == nil {
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode([]any{})
		return
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(s.agentMgr.Statuses())
}

// maxBacktestDays bounds the history a single request may load.
const maxBacktestDays = 3650

func (s *Server) handleBacktest(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Symbol    string  `json:"symbol"`
		Timeframe string  `json:"timeframe"`
		Days      int     `json:"days"`
		Strategy  string  `json:"strategy"`
		Capital   float64 `json:"capital"`
		Exchange  string  `json:"exchange"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON body")
		return
	}
	if req.Days < 0 || req.Days > maxBacktestDays {
		writeError(w, http.StatusBadRequest, fmt.Sprintf("days must be between 1 and %d", maxBacktestDays))
		return
	}
	if req.Capital < 0 || req.Capital > 1e12 || req.Capital != req.Capital {
		writeError(w, http.StatusBadRequest, "capital must be a positive number up to 1e12")
		return
	}

	// Defaults
	if req.Symbol == "" {
		req.Symbol = "BTC/USDT"
	}
	if req.Timeframe == "" {
		req.Timeframe = "1d"
	}
	if req.Days <= 0 {
		req.Days = 90
	}
	if req.Strategy == "" {
		req.Strategy = "momentum"
	}
	if req.Capital <= 0 {
		req.Capital = 10000
	}
	if req.Exchange == "" {
		req.Exchange = "binance"
	}

	adp, ok := s.adapters[req.Exchange]
	if !ok {
		writeError(w, http.StatusBadRequest, fmt.Sprintf("unknown exchange %q", req.Exchange))
		return
	}

	loader := backtest.NewDataLoader(nil, adp)
	now := time.Now().UTC()
	from := now.AddDate(0, 0, -req.Days)
	candles, err := loader.LoadCandles(r.Context(), req.Symbol, req.Timeframe, from, now)
	if err != nil {
		writeError(w, http.StatusInternalServerError, fmt.Sprintf("load candles: %s", err))
		return
	}

	strat := backtest.GetBuiltinStrategy(req.Strategy)
	if strat == nil {
		writeError(w, http.StatusBadRequest, fmt.Sprintf("unknown strategy %q", req.Strategy))
		return
	}

	eng := &backtest.Engine{Bus: s.bus}
	result, err := eng.Run(r.Context(), backtest.BacktestConfig{
		Symbol:    req.Symbol,
		Timeframe: req.Timeframe,
		From:      from,
		To:        now,
		Capital:   req.Capital,
		MakerFee:  backtest.DefaultMakerFee,
		TakerFee:  backtest.DefaultTakerFee,
		Slippage:  backtest.DefaultSlippage,
		TradeSize: backtest.DefaultTradeSize(req.Capital, candles),
	}, candles, strat)
	if err != nil {
		writeError(w, http.StatusInternalServerError, fmt.Sprintf("backtest run: %s", err))
		return
	}

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(result)
}

func (s *Server) handleAgentEvents(w http.ResponseWriter, r *http.Request) {
	if s.agentMgr == nil {
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode([]any{})
		return
	}
	limit := 50
	if l := r.URL.Query().Get("limit"); l != "" {
		if n, err := strconv.Atoi(l); err == nil && n > 0 && n <= 200 {
			limit = n
		}
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(s.agentMgr.Bus().RecentEvents(limit))
}
