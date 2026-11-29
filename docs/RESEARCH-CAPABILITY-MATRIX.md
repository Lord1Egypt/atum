# ATUM research capability matrix

**Date:** 2026-11-28 · **Branch:** `claude/pr4-remediation` · **Purpose:** an honest map of what ATUM can do for autonomous fictional-account trading research today, measured against the owner's objectives. The roadmap for the gaps is in [RESEARCH-READINESS-ROADMAP.md](RESEARCH-READINESS-ROADMAP.md).

**Classifications**

| Classification | Meaning |
|---|---|
| IMPLEMENTED AND VERIFIED | Works in the running product, with automated tests or runtime evidence |
| IMPLEMENTED BUT UNVERIFIED | The code exists and is wired in, but has never run against a real counterpart (model, market, source) |
| PARTIAL | Some of the capability exists; the gaps are listed |
| NOT IMPLEMENTED | Absent, or present only as library code that is not wired in |
| BLOCKED BY OWNER APPROVAL | Needs credentials, a licence decision, spending authorization or hardware |

"Verified" always means **verified offline**: synthetic quotes, recorded protocol fixtures and the scripted mock agent. No capability has been verified against live markets or a real model, and none of this demonstrates trading skill.

| # | Capability | Classification | What exists (evidence) | Gaps |
|---|---|---|---|---|
| 1 | Continuous multi-symbol market monitoring | IMPLEMENTED AND VERIFIED (offline) | Price streamer polls configured venues and publishes per-venue labeled events (`internal/streaming`, `TestPriceStreamer_VenuesDoNotMix`). Experiments run scheduled and price-move-triggered cycles over several symbols (`TestPriceMoveTriggersEarlyCycle`). The 45-minute soak ran several experiments continuously. | Only synthetic quotes tested; live venue feeds and cTrader BLOCKED (credentials) |
| 2 | Technical indicator analysis | IMPLEMENTED AND VERIFIED | SMA, EMA, RSI, MACD, Bollinger Bands, Ichimoku (`internal/analysis/indicators.go`, 87.8 % coverage); `analyze_market` tool | No volume-profile or order-flow indicators |
| 3 | Chart and market-structure analysis | PARTIAL | Local candle chart with provenance labels in the dashboard; market-structure *prompts* (ICT, SMC, price action, volume profile) in `strategies/*.md` | No computational market-structure detection (swing points, order blocks, liquidity levels); no chart tools for the agent; Vela or PineTS workbench BLOCKED (AGPL licence decision) |
| 4 | Strategy generation | NOT IMPLEMENTED | — | No AI indicator or strategy builder; the strategy library is collected reference material (0 executable) |
| 5 | Strategy evaluation | IMPLEMENTED AND VERIFIED (offline) | `internal/research`: train, validation and untouched held-out windows; no-trade and buy-and-hold baselines; Holm-Bonferroni selection; anchored and rolling walk-forward; cost sensitivity; causality check (see HISTORICAL-RESEARCH-VALIDATION.md) | Only the four built-in rule strategies can be evaluated |
| 6 | Historical backtesting | PARTIAL | Causal engine (next-bar fills, capacity-safe prefixes), validated paginated loader with gap reports and venue-keyed cache, CSV import with a dataset hash | Binance and Bybit range endpoints untested against live APIs; no local approved historical dataset in the repository; spot long-only |
| 7 | Fundamental and economic-event analysis | BLOCKED BY OWNER APPROVAL | `internal/analysis/news.go` holds an aggregator and keyword sentiment, not wired in | No authorized news or calendar source (RD-002 §20.6); keyword sentiment is not fundamental analysis |
| 8 | Multi-model research collaboration | IMPLEMENTED BUT UNVERIFIED | Sub-agents (market analyst, devil's advocate, narrative, reflection, correlation) with per-model callers under durable budgets; insights reach operator chat | Never run with real models; sub-agent insights are excluded from experiments by design (isolation); no structured debate or consensus protocol |
| 9 | Automated strategy comparison | IMPLEMENTED AND VERIFIED (offline) | Same as #5; `atum evaluate` CLI and `/api/v1/research/evaluate` | `internal/strategy` arena and optimizer exist as tested library code but are not wired in |
| 10 | Fictional portfolio management | IMPLEMENTED AND VERIFIED (spot long-only) | Fixed-point ledger, idempotent fills, reconciliation, isolated accounts, single risk evaluation, scoped experiments; soak test reconciled throughout and restored exactly | No short, margin, leverage, FX conversion, limit or stop orders |
| 11 | Dynamic risk management | PARTIAL | Model-independent limits: position size (aggregate per symbol), total exposure, open positions, order size, daily loss (realized plus open losses), stale-quote rejection, fees against cash | Limits are static: no volatility- or drawdown-adaptive sizing, no correlation or currency exposure limits, circuit breaker not wired to experiments, no protective orders |
| 12 | Experiment reporting and reproducibility | PARTIAL | Every cycle, tool call, usage charge and lifecycle change is an event; persona version hash recorded; accounts CSV; evaluation reports carry a dataset manifest and are deterministic | Experiment records do not capture the model, provider config or quote-source manifest; no exportable experiment report |
| 13 | Evidence-based improvement proposals | NOT IMPLEMENTED | — | RD-002 §17 evolution engine and §20.8 improvement-request workflow not built |
| 14 | Real-model autonomous research on fictional accounts | BLOCKED BY OWNER APPROVAL | Budgets (per request, per experiment, global daily), scope, fencing and audit are in place for it | A provider key with a spend limit and your authorization to spend |
| 15 | External MCP data tools | IMPLEMENTED BUT UNVERIFIED | Default-deny allowlist, read-only attestation gate, per-call audit, experiment approval; five-server mock composition test | No real MCP server connected (tool names and read-only credentials needed) |

## Summary

| Classification | Count |
|---|---|
| IMPLEMENTED AND VERIFIED (offline) | 5 (#1, #2, #5, #9, #10) |
| IMPLEMENTED BUT UNVERIFIED | 2 (#8, #15) |
| PARTIAL | 4 (#3, #6, #11, #12) |
| NOT IMPLEMENTED | 2 (#4, #13) |
| BLOCKED BY OWNER APPROVAL | 2 (#7, #14) |

ATUM is a sound offline foundation for fictional-account research. It is not yet an autonomous research system: it cannot generate strategies, use fundamental data, or show any behaviour with a real model.
