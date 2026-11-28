# ATUM repository audit (RD-002 gate G0)

**Audited revision:** `77061eab9a27ce92ddee70e523ae40c69356ba05` (GitHub `main`, 2026-11-28), then `13acb3e` (removal of `.commandcode/` only).
**Auditor:** Claude Code (developer role, AGENTS.md). Independent Codex review has not happened yet.
**Method:** I ran the baseline toolchain commands and did a targeted read of the core execution, risk, API, MCP and backtest paths. Every finding below is marked **VERIFIED (code read)**, **VERIFIED (test)** or **HYPOTHESIS**. This is not yet a line-by-line audit of all ~20k lines of Go.

## 1. Baseline results

| Command | Exit | Notes |
|---|---|---|
| `go version` | 0 | go1.25.0 linux/amd64, matching `go.mod` (`go 1.25.0`). The README's "Go 1.21+" is stale. |
| `go mod verify` | 0 | All modules verified. |
| `go vet ./...` | 0 | No findings. |
| `go build ./cmd/atum` | 0 | |
| `go test ./...` | 0 | 25 packages pass, 63 `_test.go` files. |
| `go test -race ./...` | 1 → 0 | At baseline 24/25 packages passed. `internal/subagent` failed with a **data race in the test mock** `mockSubAgent` (bool fields written in `Start` and read in `Status`), not in production code. I fixed it with `atomic.Bool` in `manager_test.go`; `-race -count=3` now passes. |
| Web build (`web/`, `tsc -b && vite build`) | NOT RUN | The only lockfile is `bun.lock`, and Bun is not installed on the audit host. |
| CLI/plugin Bun tests | NOT RUN | Same reason: no Bun. |
| Docker | NOT RUN | The repository has no Dockerfile or Compose file (RD2-014 confirmed). |

Every `go.mod` requirement is marked `// indirect`, even direct imports such as chi, sqlite and yaml. Running `go mod tidy` would fix the metadata. It does not change the build.

## 2. Inventory

- About 20,200 lines of non-test Go in `cmd/` and `internal/`. The largest files are `cmd/atum/main.go` (2,422 lines), `internal/agent/tools.go` (1,073), `internal/adapter/bybit/bybit.go` (849) and `internal/adapter/binance/binance.go` (656).
- The SQLite schema (`internal/database/migrations.go`) has these tables: trade_episodes, semantic_rules, user_profile, conversations, audit_log, knowledge_graph, candle_cache, alerts and alert_history. **There are no tables for virtual accounts, orders, fills, a ledger, experiments, runs or budgets.** Migrations are unversioned `CREATE ... IF NOT EXISTS` statements (RD2-013 confirmed).
- `serve()` (`cmd/atum/main.go:176`) registers only the Binance and Bybit adapters, built from the config. **The simulation adapter is never registered in the server.** A default install therefore has no execution venue at all, and a configured install has only real exchanges (RD2-006 confirmed).

## 3. Findings register

Severity follows AGENTS.md: P0 is a critical boundary violation or severe data corruption; P1 is a high-impact correctness or security defect.

| ID | Sev | Status | Finding | Evidence |
|---|---|---|---|---|
| G0-01 | **P0** | VERIFIED (code read) | **Real-money execution can be reached from chat.** `place_order` → `execPlaceOrder` calls `adapter.PlaceOrder` on whatever adapter is selected. When Binance is configured without `environment: testnet`, that is a signed `POST https://api.binance.com/api/v3/order`. No risk check, confirmation or mode check sits in between. `agent.auto_trade` and `agent.confirmation` exist in the config but are **never read by any enforcement code**. | `internal/agent/tools.go:664-705`, `internal/adapter/binance/binance.go:223-243`, `internal/config/config.go:82-83` (grep finds no other use) |
| G0-02 | **P0** | VERIFIED (code read) | **The risk check fails open.** With no risk engine, `risk_check` returns `{"allowed":true}`. | `internal/agent/tools.go:583-585` (RD2-001) |
| G0-03 | **P0** | VERIFIED (code read) | **Fabricated $10,000 balance.** `risk_check` and `calculate_position_size` start from 10,000, add the real stablecoin balance, then subtract 10,000 only if the total exceeds it. A $0 account is reported as $10,000. A $5,000 account is reported as $15,000. | `internal/agent/tools.go:594-605, 637-649` |
| G0-04 | **P0** | VERIFIED (code read) | **The simulator credits sells without holdings (ATUM-001).** On a SELL, `closePosition` silently does nothing when no position exists, and `balances["USDT"] += price*size` still runs. Selling assets you do not own creates money. | `internal/adapter/simulation/simulation.go:97-100,130-140` |
| G0-05 | P1 | VERIFIED (code read) | **Simulator limit orders fill instantly at the market price (ATUM-002).** `PlaceOrder` ignores `Type` and `Price`, so every order fills immediately at the stored price. `CancelOrder` always errors and `GetOpenOrders` returns nil. | `simulation.go:80-112,142-148` |
| G0-06 | P1 | VERIFIED (code read) | **The simulator has no spread (ATUM-003).** Bid equals ask equals last. The order book is a fabricated ±1 level of size 10, whatever the instrument's scale. | `simulation.go:59,73-77` |
| G0-07 | P1 | VERIFIED (code read) | **Simulator state lives only in memory and uses float64 (ATUM-005/006).** Balances, positions and orders are lost on restart, and there are no fees in the simulator. | `simulation.go:13-23` |
| G0-08 | **P0** | VERIFIED (code read) | **The inbound MCP server returns fabricated results (RD2-003).** `place_order` returns `{"order_id":"paper-001","status":"filled"}` without touching any state. `get_portfolio` returns a hardcoded 10,000 balance, `get_price` returns 0, and `get_positions` and `get_memory` return empty lists. | `internal/mcp/server.go:290-400` |
| G0-09 | **P0** | VERIFIED (code read) | **The API has no authentication and CORS allows any origin.** Every `/api/v1/*` route, including `POST /chat`, which can reach G0-01, has no auth middleware. CORS is `AllowedOrigins: ["*"]` and the WebSocket `CheckOrigin` always returns true. The default bind is `127.0.0.1`, but any web page open in the operator's browser can make requests to it. | `internal/api/server.go:66-70,113-138`, `internal/api/websocket.go:134` (RD2-004, ATUM-008/009) |
| G0-10 | P1 | VERIFIED (code read) | **The backtest fills on the same bar it decides on.** The strategy is evaluated on a window that includes the current bar's close, and the fill happens at that same `Close`. SL/TP are checked only against `Close`, never against bar high or low. Both bias results optimistically. | `internal/backtest/engine.go:60-100` (RD2-005, ATUM-004) |
| G0-11 | P1 | VERIFIED (code read) | **`POST /api/v1/backtest` uses zero fees and zero slippage.** The handler leaves Maker/Taker/Slippage at 0, while the agent `backtest` tool uses 0.1% and 0.05%. The same request gives different results by path. | `internal/api/server.go:231-237` vs `internal/agent/tools.go:786-796` |
| G0-12 | P1 | VERIFIED (code read) | **Provider endpoints are hardcoded and duplicated, and OpenRouter is a built-in route.** Base URLs are hardcoded in `agent.go:99-101,144,432` and again in `subagent/llm.go:37-42`, and both include `openrouter`. Arbitrary OpenAI-compatible endpoints cannot be configured (RD2-011). | |
| G0-13 | P1 | VERIFIED (code read) | **The Gemini API key goes in the URL query string** (`...:generateContent?key=%s`), so it can leak into error messages, proxy logs and HTTP traces. Google accepts the `x-goog-api-key` header instead. | `internal/agent/agent.go:432` |
| G0-14 | P1 | VERIFIED (code read) | **Sub-agent insights go to a context builder nobody reads (RD2-009).** `ctxBuilder` gets the insights, but the chat agent is built separately in `api.NewServer`. Line 468 says `_ = ctxBuilder // ctxBuilder will be used by chat engine in future`. | `cmd/atum/main.go:239,442-468` |
| G0-15 | P1 | VERIFIED (code read) | **The agent loop only runs per request, with a fixed 10 tool iterations (RD2-007).** There is no experiment lifecycle. | `internal/agent/agent.go:21` |
| G0-16 | P1 | VERIFIED (code read) | **The MCP client supports only stdio subprocesses (RD2-012).** | `internal/api/server.go:81`, `internal/mcp/client.go` |
| G0-17 | P1 | VERIFIED (inventory) | **No Dockerfile, Compose file, `.env.example` or CI test workflow (RD2-014).** The only workflow is `claude.yml`, an owner-triggered Claude Code workflow. | |
| G0-18 | P1 | HYPOTHESIS | The strategy-library corpus (4,405 files) has only 32 reported usable backtests (RD2-015). I have not rerun it. | `strategy-library/BACKTEST_RESULTS.md` |
| G0-20 | P2 | VERIFIED (code read) | The TypeScript CLI calls `GET/POST /api/v1/config`, which the Go server never registers, so `config`, `risk` and `agent` commands made through the TS CLI fail with 404. | `cli/src/index.ts:81-218`, `internal/api/server.go` routes |
| G0-21 | P1 | VERIFIED (code read) | `POST /api/v1/backtest` never sets `TradeSize`, so `OpenPosition` runs with size 0 and the endpoint cannot produce a real trade. | `internal/api/server.go:231-237` |
| G0-22 | P2 | VERIFIED (code read) | `atum models setup` stores the entered API key in the encrypted vault, but the agent reads keys only from environment variables (`ModelConfig.ResolveAPIKey`), so a key entered in the wizard is never used. The wizard could also panic on keys shorter than 8 characters (fixed in G4). | `cmd/atum/main.go` modelsSetup, `internal/config/config.go` ResolveAPIKey |
| G0-23 | **P0** | VERIFIED (code read + test) | **External MCP tools were exposed without any allowlist.** Every tool of every configured MCP server was offered to the model, including a broker server's order tools, which bypassed the virtual-only boundary. Calls had no timeout, so a hung server blocked the agent forever. The first stdout line was taken as the reply, so a notification broke the stream. Exposed names (`server:tool`) contain `:`, which provider tool-name rules reject. | `internal/mcp/client.go`, `internal/agent/mcpbridge.go` at baseline |
| G0-24 | P1 | VERIFIED (test) | `database.Open` ran `PRAGMA journal_mode/foreign_keys` with `db.Exec`, which configures only one pooled connection, and set no `busy_timeout`. Concurrent writers (for example an experiment loop and an operator stop) failed with `SQLITE_BUSY`, and foreign keys were enforced only on some connections. | `internal/database/db.go` at baseline; reproduced by `internal/experiment` tests |
| G0-25 | P2 | VERIFIED (test) | API error bodies were built by string concatenation with request parameters and error text (`{"error":"exchange not configured: `+exchange+`"}`), allowing JSON injection or breakage in responses. `/chat` had no body, message-count or role limits (unbounded paid tokens per request). `limit` and `depth` were unbounded, and backtest `days` was unbounded (very large candle fetches). | `internal/api/exchange.go`, `llm.go`, `server.go` at baseline |
| G0-26 | P1 | VERIFIED (code read + browser) | **The dashboard showed fabricated figures as the user's portfolio.** Analytics charts (equity "vs S&P 500", drawdown, allocation, monthly returns, risk, top movers) came from seeded generators and literals. `PortfolioSummary` fell back to "$10,245.80 / 68.5% win rate", `PositionsTable` to six invented positions, `RecentTrades` to invented fills, and `MarketOverview` to hardcoded prices, whenever live data was missing. | `web/src/components/*.tsx` at baseline |
| G0-27 | P1 | VERIFIED (browser) | Introduced in G1-c and fixed before merge: the global origin filter also covered static assets. Module scripts and CSS are fetched with an `Origin` header, so on any port other than the default the dashboard loaded blank (403 on its JS bundle). Same-origin API calls on such ports were also refused. | `internal/api/server.go` (G1-c) |
| G0-28 | **P0** | VERIFIED (test + browser) | **Fictional orders failed under concurrency.** The ledger `Fill` used a deferred transaction (read, then write). In WAL mode, a commit by another connection in between makes the upgrade fail immediately with `SQLITE_BUSY`, without the busy wait: 197 of 200 fills failed against concurrent writers, and an experiment's first order failed in the container. | `internal/database/db.go` DSN, `internal/ledger/store.go` |
| G0-29 | P2 | VERIFIED (browser) | `PositionsTable` mapped `side === 'long'` to Long, but the server sends `BUY`, so every long position would show as Short. P&L had no minus sign and no rounding. | `web/src/components/PositionsTable.tsx` |
| G0-30 | P1 | VERIFIED (test) | `POST /api/v1/backtest` built `DataLoader` with a nil database, so the cache read dereferenced a nil `*sql.DB` and every request panicked (500 from the recoverer). `GetBuiltinStrategy` silently ran RSI for unknown or misspelled names. | `internal/api/server.go`, `internal/backtest/data.go`, `internal/backtest/strategy.go` |
| G0-19 | P2 | VERIFIED (code read) | `go.mod` marks every requirement `// indirect`. | `go.mod` |

## 4. Remediation order

G1 must pass before any autonomous virtual mutation is enabled (RD-002 §12).

1. **G1-a: research-only execution boundary.** Order tools reach only an ATUM-owned virtual venue, and external adapters are execution-denied regardless of config. Risk checks fail closed and the fabricated balances are removed. MCP stubs return explicit `unsupported` instead of fake fills. Regression tests cover G0-01/02/03/08.
2. **G1-b: simulator accounting.** Reject sells without holdings, model a bid/ask spread and fees, and reject limit orders until they are really supported. Regression tests cover G0-04/05/06.
3. **G1-c: API auth and origin policy.** Bearer token from a secret file or environment variable, a CORS allowlist and a WebSocket origin check. Tests cover G0-09.
4. **G1-d: backtest causality.** Fill at the next bar's open and check SL/TP against bar high and low. Give both entry points the same cost model. Tests cover G0-10/11.
5. **G1-e: persistent virtual ledger.** Fixed-point amounts, SQLite tables for accounts, orders, fills and ledger, idempotency keys and per-account isolation. Tests cover G0-07 and RD2-013.

After G1 comes G2: Docker, `.env.example` and the offline fixture demo.

## 5. Disposition (updated as fixes land)

Each fix is a separate stacked pull request on the Gitea development repository. None is merged; every one needs independent review (Codex) and a maintainer decision.

| Finding | Fix | Branch / PR | Evidence |
|---|---|---|---|
| G0-01, G0-02, G0-03, G0-08 | `internal/execution.Gateway`: virtual-only routing that fails closed, with real balances only | `claude/g1a-execution-boundary` (#2) | `internal/execution/gateway_test.go`, `internal/agent/tools_test.go`, MCP/GraphQL unsupported tests |
| G0-04, G0-05, G0-06 | Simulator bid/ask, fees, holdings check, MARKET-only | `claude/g1b-simulator-accounting` (#3) | `internal/adapter/simulation/simulation_test.go` |
| G0-09 | Bearer token, origin allowlist, query-free logs | `claude/g1c-api-auth` (#4) | `internal/api/auth_test.go`, `internal/security/authtoken_test.go`, real-binary smoke |
| G0-10, G0-11, G0-21 | Next-bar-open fills, intrabar stops, shared cost model | `claude/g1d-backtest-causality` (#5) | `internal/backtest/causality_test.go` |
| G0-07, RD2-013 | Persistent fixed-point ledger (`internal/ledger`), versioned migrations, idempotent fills, reconciliation; `serve` registers the configured virtual account | `claude/g1e-persistent-ledger` (#6) | `internal/ledger/ledger_test.go`, real-binary restart smoke |

| G0-17 (RD2-014) | Dockerfile, compose.yaml, .env.example, .dockerignore, CI workflow, offline smoke script, verified backup command, Go serves the dashboard | `claude/g2-docker-offline` (#7) | `scripts/smoke-offline.sh` PASS, docs/TEST-EVIDENCE.md G2 table |

| G0-12, G0-13 | `internal/provider` registry shared by agent and sub-agents; configurable OpenAI-compatible endpoints; OpenRouter removed from built-ins and the wizard; Gemini key in a header; no redirects; body cap | `claude/g4-provider-registry` (#8) | `internal/provider/provider_test.go`, `internal/agent/provider_test.go` |

| G0-23, part of G0-16 | MCP default-deny allowlist, execution-tool block, provider-safe namespacing, deadlines, ID-matched responses, bounded and labeled results | `claude/g3-mcp-allowlist` (#9) | `internal/mcp/client_test.go` (fixture stdio server) |

| G0-15 (part), G0-24 | Persistent autonomous experiments with bounded scheduled cycles, pause/resume/stop with cancellation, restart-safe pausing, REST API, audit; DSN pragmas on every connection with busy_timeout; gateway rejects cancelled contexts | `claude/g5-experiment-runtime` (#10) | `internal/experiment/experiment_test.go`, `internal/api/experiments_test.go`, `internal/database/db_test.go`, Docker smoke |

| G0-25 | Encoder-built JSON errors everywhere; chat 1 MiB / 100 messages / 200k characters / user-assistant roles only; limit 1-1000, depth 1-500, days up to 3650, bounded capital | `claude/g7a-api-input-hardening` (#11) | `internal/api/input_test.go` |

| G0-26, G0-27, G0-28, G0-29 | Fabricated UI fallbacks removed (honest empty states; Analytics shows a "not connected" notice); new Runs tab for experiments; origin checks scoped to API/WS with same-origin allowed and Compose origins following ATUM_PORT; `_txlock=immediate` for all transactions; position side and P&L formatting fixed; price events carry venue and timestamp | `claude/g5b-dashboard-experiments` (#13) | `scripts/ui_check.py` (headless Chromium) PASS, `TestFillsSurviveConcurrentWriters`, `TestDashboardAssetsAndSameOriginOnAnyPort`, smoke PASS |

| G0-14, RD2-008 | Sub-agent insights go to the chat agent's prompt (stable order, age shown, stale ones dropped after 30 min, capped at 1500 characters, labeled as hypotheses); the unused builder is removed; the portfolio snapshot covers all connected venues (fictional first, up to 5) instead of one picked by random map order | `claude/g5c-subagent-insights` (#14) | `TestSubAgentInsightsInPrompt`, `TestPortfolioSnapshotCoversAllVenues` |

| part of G5-D | Read-only accounts API: exact balances, cost basis, live reconciliation; order history in JSON and formula-safe CSV export | `claude/g5d-accounts-api` (#15) | `TestAccountsAPI`, Docker smoke |

| G0-15 (part) | Deterministic price-move triggers for experiments (debounced; trigger recorded and stated to the agent); Runs form field | `claude/g5e-event-triggers` (#16) | `TestPriceMoveTriggersEarlyCycle`, web build |

| G5H (part) | Reviewed, embedded, versioned core and 7 persona prompts; persona selected per experiment with server-recorded version; stale versions refused; `/api/v1/personas`; Runs selector | `claude/g5h-persona-prompts` (#17) | `internal/prompts` tests, `TestPersonaPromptAndVersionRecorded`, ui_check PASS |

| G2A (L01) | `atum doctor`: offline installation checks with READY/DEGRADED/BLOCKED; runs in the container; part of the smoke test | `claude/g2a-doctor` (#19) | `cmd/atum/doctor_test.go`, container run READY |

| G0-30 | Nil-safe DataLoader; unknown strategies are errors; evaluation harness with `atum evaluate --csv` and `POST /api/v1/research/evaluate` | `claude/g6-evaluation-harness` (#20), `claude/g6b-evaluate-entrypoints` (#22) | `TestDataLoaderWithoutDatabase`, `TestEvaluateEndpointValidation`, `internal/research` tests |

| G0-16 (RD2-012), G5C | MCP Streamable HTTP transport (session, SSE, bearer from env, HTTPS rule, no redirects); five-server composition test | `claude/g3b-mcp-http` (#23) | `internal/mcp/http_test.go` |

Still open: G0-15 (other event triggers), G0-18, G0-20, G0-22, plus the G4 budget/Responses/streaming work listed in docs/PROVIDER-COMPATIBILITY.md belong to later gates (G2 Docker, G3 data/MCP, G4 provider registry, G5 runtime). The in-memory `simulation.SimAdapter` remains for tests and fixtures; the running server uses the ledger venue.
