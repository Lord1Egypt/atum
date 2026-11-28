# RD-002 v1.5 requirements traceability

**Requirements:** `docs/ATUM_IMPLEMENTATION_REQUIREMENTS_v1.5.md` (ATUM-RD-002 revision 1.5, 2026-11-27) · **Code:** branch `claude/pr4-remediation` (second remediation round) · **Date:** 2026-11-28.

**Granularity.** One row per RD-002 section or subsection (about 80 requirement groups). Many subsections contain several requirements; a row is PASS only if every requirement in it that applies to the current deployment passes. References name files and functions rather than line numbers, because line numbers move with every commit.

**Statuses.** PASS, PARTIAL (some requirements met, the rest listed), FAIL, BLOCKED (needs credentials, a licence decision or another owner action), NOT RUN (not built or not tested), NOT APPLICABLE. All evidence is offline: synthetic quotes, recorded protocol fixtures and the scripted mock agent. None of it says anything about trading skill.

Nothing in RD-002 was changed to make this table look better.

## Sections 1–3: mission, audit, architecture

| Req | Description | Implementation | Tests / evidence | Status | Remaining work and dependencies |
|---|---|---|---|---|---|
| §1 | Fictional-only boundary; no real-money execution | `internal/execution/gateway.go` (`Place`, `IsVirtual`); MCP execution-name block in `internal/mcp/client.go` | `internal/execution/gateway_test.go` (external venue denied), `TestScopeBlocksCrossAccountAccess` | PASS (offline) | Boundary must be re-proved whenever a new adapter or tool is added |
| §1 | No implicit OpenRouter | `internal/provider/provider.go` `Builtins` (no OpenRouter) | `internal/subagent/llm_test.go:TestNewLLMCallerOpenRouterNotBuiltIn` | PASS | — |
| §2.1 | Baseline audit with exact revision and logs | `docs/REPOSITORY-AUDIT.md`, `docs/TEST-EVIDENCE.md` | baseline logs | PASS | — |
| §2.2 | Preliminary findings verified | `docs/REPOSITORY-AUDIT.md` G0-01 to G0-30 | per-finding tests | PASS | — |
| §3 | Extend, do not replace | Go/SQLite backend and React frontend kept | git history | PASS | — |

## Section 4: data without MT5

| Req | Description | Implementation | Tests / evidence | Status | Remaining |
|---|---|---|---|---|---|
| §4.1 | cTrader Open API read-only market data | none | — | BLOCKED | Needs cTrader credentials (OAuth `accounts` scope) and approval; build with offline fixtures first |
| §4.2 | Crypto and historical data | `internal/backtest/data.go` (`LoadDataset`, `RangeCandles`), Binance and Bybit `GetCandlesRange` | `internal/backtest/data_range_test.go` (7 tests) | PARTIAL | Range endpoints not exercised against live APIs; OKX, MQL5 and DEX adapters have no range support (reported as incomplete data) |

## Section 5: MCP

| Req | Description | Implementation | Tests / evidence | Status | Remaining |
|---|---|---|---|---|---|
| §5 | Default-deny allowlist, timeouts, untrusted labels, both transports | `internal/mcp/client.go`, `internal/mcp/http.go` | `internal/mcp/client_test.go`, `http_test.go:TestFiveServerComposition` | PASS (offline) | Real servers not connected (owner tool names and credentials needed) |
| §5 | Read-only guarantee for external tools | `attest_read_only` gate and allowlist (`internal/api/server.go` `mcpServerAllowed`); per-call audit (`mcp.ClientManager.SetAudit`); capability `CapExternal` with per-tool experiment approval (`internal/agent/scope.go`) | `TestMCPServerRequiresAttestationAndAllowlist`, `TestExternalCallsAudited`, `TestUnclassifiedAndExternalToolsFailClosed` | PARTIAL | Read-only rests on the operator's attestation of provider-side read-only credentials; ATUM cannot verify an external server |
| §5 | Secrets not passed to MCP servers; cancellation; bounds | minimal env, caller context, 64 KiB args, 4 concurrent HTTP calls | `TestStdioServerDoesNotInheritSecrets`, `TestStdioCallHonorsCancellation`, `TestOversizedArgumentsRejected` | PASS | — |

## Section 6: inference providers

| Req | Description | Implementation | Tests / evidence | Status | Remaining |
|---|---|---|---|---|---|
| §6.1 | Registry; Chat Completions, Responses, Anthropic, Gemini | `internal/provider/provider.go`, `internal/agent/agent.go`, `responses.go` | `internal/provider/provider_test.go`, `internal/agent/*_test.go` | PASS (fixtures) | No live provider run (credentials) |
| §6.2 | OpenCode concrete test case | `opencode` builtin in `internal/provider/provider.go` | provider tests with recorded requests | PARTIAL | Live OpenCode round trip BLOCKED (credentials) |
| §6.3 | Subscription or native clients (optional) | none | — | NOT RUN | Optional; policy-gated |
| §6.4 | Cost controls and model selection | `internal/budget` (`All`, `DailyMeter`), `internal/agent/metered.go`, `internal/experiment/meter.go`; global daily tokens and USD, per-experiment tokens and USD, sub-agent daily budget | `TestTokenBudgetNeverOvershoots`, `TestCostCapReservesUpperBoundBeforeEachRequest`, `TestUsageKnownVsMissingAllProtocols`, `TestNoUnmeteredProviderPath`, `TestGlobalMeterChargesChatAndExperiments`, `TestCancelledRequestChargedInFull`, `internal/budget/budget_test.go` | PASS (fixtures; application-enforced) | Per-experiment model selection not built; only a provider-side spend limit is an external billing guarantee |

## Section 7: autonomous runtime

| Req | Description | Implementation | Tests / evidence | Status | Remaining |
|---|---|---|---|---|---|
| §7.1 | Independent execution and lifecycle | `internal/experiment/experiment.go` (generations, join, fencing, recovery) | `experiment_test.go`, `remediation_test.go` (`TestNoOverlapAfterPauseResume`, `TestRapidLifecycleTransitions`, `TestRestartChargesOutstandingReservations`) | PASS (offline) | Ten parallel sessions not demonstrated (`experiments.max_running` default 2) |
| §7.2 | Research capabilities and initiative | price-move triggers, persona contract, tool loop | `TestPriceMoveTriggersEarlyCycle`, `TestExperimentWithMockAgentAndGateway` | PARTIAL | Behaviour with a real model not observed |
| §7.3 | Sub-agents and memory | `internal/subagent`, `internal/memory`; insights and shared memory excluded from experiment prompts | `TestScopedPromptExcludesOtherAccounts`, sub-agent tests | PARTIAL | No per-experiment memory namespace; sub-agent spend is a global daily budget, not attributed per experiment |

## Section 8: virtual execution, accounting and risk (P0 gate)

| Req | Description | Implementation | Tests / evidence | Status | Remaining |
|---|---|---|---|---|---|
| §8 bullet 1 | Authorization at the kernel boundary, atomically before mutation; fail closed | `execution.Gateway.evaluate` (the single risk evaluation for `Preview` and `Place`), capability authorization (`agent.authorize`), run fencing (`Scope.Authorize`) | `TestRiskCheckMatchesExecution`, `TestPreviewAndPlaceAgree`, `TestStaleRunCannotTrade`, `TestUnclassifiedAndExternalToolsFailClosed`, `TestScopeBlocksCrossAccountAccess`, `TestGatewayFillUsesAuthorizedQuote` | PASS | — |
| §8 bullet 2 | Exact fixed-point ledger, idempotency, transactions | `internal/ledger` (Units 1e-8, append-only ledger, migration v2) | `internal/ledger/ledger_test.go` (conservation, concurrency, restart, `TestIdempotencyConflictRejected`) | PARTIAL | Long/short, multi-currency conversion and partial fills are not implemented (spot long-only); property or fuzz tests not added |
| §8 bullet 3 | Shared execution model; label unsupported features | MARKET only; buys at ask, sells at bid, proportional fee | `TestUnenforcedStopLossRejected`, gateway tests | PARTIAL | Stop/limit orders, margin, leverage, financing and slippage beyond the spread are unsupported and are now rejected or labeled |
| §8 bullet 4 | Model-independent risk policy, daily loss, stale-data rejection | `internal/risk/engine.go`; `Gateway.dailyPnL`, `validQuote` | `TestDailyLossLimitFromRealized`, `TestDailyLossLimitFromUnrealized`, `TestDailyLossUnavailableFailsClosed`, `TestInvalidQuotesRejected` | PARTIAL | Correlated and currency exposure, drawdown halt and per-cycle activity limits not built |
| §8 bullet 5 | Circuit breaker, dead switch, watchdog | `internal/risk/circuit.go`, `internal/security/watchdog.go` | existing unit tests | PARTIAL | Not wired to experiment termination; no dead switch |
| §8 bullet 6 | No real order endpoint reachable from any surface | gateway refuses non-virtual venues; MCP execution block | gateway and MCP tests | PASS (offline) | Plugins and imported strategies are not executed; keep it that way |

## Sections 9–11: strategy library, deployment, dashboard

| Req | Description | Implementation | Tests / evidence | Status | Remaining |
|---|---|---|---|---|---|
| §9 | Strategy library and scientific arena | `internal/research` (windows, baselines, Holm-Bonferroni selection, anchored and rolling walk-forward, annualized and benchmark-relative metrics, cost sensitivity, causality check, manifest); `strategy-library/INTEGRITY.json` | `internal/research/*_test.go`; HISTORICAL-RESEARCH-VALIDATION.md | PARTIAL | No approved real dataset; 4,403 library files verified against upstream, 0 executable |
| §10.1 | Dockerfile, Compose, `.env.example` | `Dockerfile` (digest-pinned, distroless debian13, nonroot), `compose.yaml` | `scripts/smoke-offline.sh` PASS | PASS (amd64) | — |
| §10.2 | `.env.example` interface | `.env.example` | smoke | PASS | — |
| §10.3 | Setup experience and verification | `atum doctor`, DEPLOYMENT.md | smoke (doctor step) | PASS | — |
| §11 | Dashboard, CLI, observability | `web/`, `cli/`, `atum` subcommands | ui_check.py PASS; CLI 47/47 | PARTIAL | No per-experiment WebSocket stream; no CLI-to-endpoint contract test for every command |

## Sections 12–14: gates, deliverables, sources

| Req | Description | Implementation | Tests / evidence | Status | Remaining |
|---|---|---|---|---|---|
| §12 G0 | Audit and baseline | REPOSITORY-AUDIT.md, this audit | — | PASS | — |
| §12 G1 | Accounting, risk, security foundation | gateway, ledger, scope, budgets | see §8 rows | PASS (offline, spot scope) | Unsupported order types remain unsupported |
| §12 G2 | Docker, config, offline workflow | — | smoke PASS | PASS (amd64); ARM64 PARTIAL | Physical ARM64 NOT RUN |
| §12 G3 | Data and MCP | — | see §4, §5 | PARTIAL | cTrader BLOCKED |
| §12 G4 | Model registry | — | see §6 | PASS (fixtures) | Live providers BLOCKED |
| §12 G5 | Autonomous runtime | — | see §7 | PARTIAL | Ten sessions, memory isolation |
| §12 G6 | Evaluation and arena | — | see §9 | PARTIAL | Approved dataset; corpus runtime (licence) |
| §12 G6A–G6D | Quantitative workbench | none | — | BLOCKED | PineTS AGPL licence decision |
| §12 G7 | Release candidate | — | — | NOT RUN | Soak test, release artifacts |
| §13 | Final deliverables and stopping conditions | this document set | — | PARTIAL | — |
| §14 | Source register | REPOSITORY-AUDIT.md | — | PASS | — |

## Section 15: quantitative workbench

| Req | Description | Status | Remaining |
|---|---|---|---|
| §15.1 | Upstream investigation and licensing gate | BLOCKED | PineTS is AGPL-3.0; owner decision required before any integration |
| §15.2 | AI indicator and strategy builders | NOT RUN | Not built |
| §15.3 | PineTS runtime and corpus validation | BLOCKED | Licence decision |
| §15.4 | Bounded automatic backtest loop | NOT RUN | Not built |
| §15.5 | Chart tools and Vela workstation | NOT RUN | Not built |
| §15.6 | Independent strategy validation and promotion | NOT RUN | Not built |
| §15.7 | Compose and dashboard integration | NOT RUN | Not built |
| §15.8 | Upstream source register | PARTIAL | Recorded in the requirements document only |

## Section 16: high-agency research environment

| Req | Description | Implementation | Status | Remaining |
|---|---|---|---|---|
| §16.1–16.2 | Owner intent and deep research mandate | this audit and REPOSITORY-AUDIT.md | PARTIAL | — |
| §16.3 | Agent workstation and closed-loop feedback | experiments, events, Runs tab | PARTIAL | No feedback tools for agents |
| §16.4 | Personas and boundaries | `internal/prompts` (7 hash-versioned personas) | PASS (offline) | Behaviour with real models NOT RUN |
| §16.5 | Five simultaneous MCP servers | `TestFiveServerComposition` | PASS (offline) | Real servers BLOCKED |
| §16.6 | ATUM-owned accounts and research API | `internal/ledger`, `internal/api/accounts.go` | PARTIAL | Archive and reset endpoints not built; scoped research-client permissions not built (one operator token) |
| §16.7 | Token-efficient runtime and task contracts | persona contract and task prompt in `experiment.cycle` | PARTIAL | Not measured with a real model |
| §16.8 | Security sweep and hardening | SECURITY-AUDIT.md; pinned scanners in CI | PASS (with residual risks) | See SECURITY-AUDIT.md §4 |

## Sections 17–18: evolution engine and deployment controller

| Req | Description | Status | Remaining |
|---|---|---|---|
| §17.1–17.8 | Evolution engine (feedback, telemetry, GitHub issue lane, staging) | NOT RUN | Not built |
| §18.1–18.7 | Deployment controller, checkpoint and cutover, hot reload, rollback | NOT RUN | Not built; releases are manual (Gitea first, then GitHub). Backup exists (`atum backup`); restore is a documented file copy |

## Sections 19–20: independent review, trading intelligence

| Req | Description | Implementation | Status | Remaining |
|---|---|---|---|---|
| §19.1–19.3 | Independent end-to-end review and discovery | ATUM-END-TO-END-REVIEW.md, FULL-REPOSITORY-AUDIT.md | PASS (developer review; independent re-review pending) | — |
| §20.1 | Independent market researcher, not a signal bot | experiment loop with abstain option | PARTIAL | Real-model behaviour NOT RUN |
| §20.2 | Versioned persona prompts | `internal/prompts`, docs/ATUM-TRADING-PERSONA-PROMPTS.md | PASS | — |
| §20.3 | Multidisciplinary analysis workbench | technical indicators in `internal/analysis` | PARTIAL | Fundamental data not integrated |
| §20.4 | TradingView, local indicators, libraries | TradingView embed removed from the authenticated dashboard (A12); local chart | PARTIAL | Licensed external charting needs an isolated, approved integration |
| §20.5 | Strategy ensemble of 5–10 evidence-backed candidates | none | NOT RUN | Needs historical readiness (RELEASE-READINESS gate 3) |
| §20.6 | One or two authorized news and economic sources | news analysis code exists, no authorized source configured | BLOCKED | Source selection and credentials |
| §20.7 | Continuous opportunity discovery | scheduled and price-triggered cycles | PARTIAL | — |
| §20.8 | Trading agents request; coding agents implement | research agent has no shell, repository or deployment access | PASS | Improvement-request workflow not built |
| §20.9 | Deliverables and acceptance | — | PARTIAL | — |

## Outstanding owner decisions and credentials

1. ~~Go toolchain~~: Go 1.26.11 approved by the owner.
2. cTrader read-only credentials (§4.1).
3. One model provider key with a spend limit for the first real-model run (§6, §20).
4. MCP server tool names for `allow_tools`, ideally with read-only credentials (§5).
5. PineTS AGPL licensing (§15).
6. News and economic data source (§20.6).
7. Authorization to notify upstream authors and rewrite git history for the third-party credentials (R07; SECURITY-AUDIT.md §7.3).
8. Physical ThothOS ARM64 access for device validation.
