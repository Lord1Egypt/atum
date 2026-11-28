# Research readiness roadmap

**Date:** 2026-11-28 · **Basis:** [RESEARCH-CAPABILITY-MATRIX.md](RESEARCH-CAPABILITY-MATRIX.md), [RELEASE-READINESS.md](RELEASE-READINESS.md).

This is an ordered plan for the missing capabilities. It is deliberately not part of the current remediation. Each step is a separately reviewable change set, with its own tests and evidence. Steps marked **owner** need a decision, credentials or spending authorization first.

## Phase 1: first honest real-data research (historical)

| # | Step | Depends on | Acceptance evidence |
|---|---|---|---|
| 1.1 | **owner:** approve one historical data source (for example Binance public klines) and a storage location | — | written approval |
| 1.2 | Record an approved dataset through the paginated loader: manifest, gap report and SHA-256, stored outside the repository | 1.1 | dataset manifest; reload reproduces the hash |
| 1.3 | Serial-correlation-robust significance (block bootstrap or Newey-West) alongside Holm-Bonferroni | — | tests with autocorrelated fixtures |
| 1.4 | Regime segmentation of results (volatility and trend terciles) | — | per-regime tables in reports |
| 1.5 | Parameterized strategies, with fitting strictly inside walk-forward training blocks and the parameter count added to the multiple-testing family | 1.3 | leakage tests; families grow with the parameter grid |
| 1.6 | Evaluate the built-in strategies on the approved dataset and publish the negative results too | 1.2 to 1.4 | committed report with manifest |

## Phase 2: first real-model forward-paper run

| # | Step | Depends on | Acceptance evidence |
|---|---|---|---|
| 2.1 | **owner:** one provider key with a provider-side spend limit; set `global_max_cost_usd_per_day` and per-experiment caps | — | config review |
| 2.2 | Record the model, provider config hash and quote-source manifest in each experiment record | — | tests; experiment export |
| 2.3 | Exportable experiment report (decisions, tool calls, orders, usage, PnL, abstentions) | 2.2 | CSV and JSON export tests |
| 2.4 | One fictional account, one symbol, small cap, synthetic quotes first, then read-only observed quotes | 2.1 to 2.3 | spend matches provider billing; budget never exceeded |
| 2.5 | Compare against a no-trade baseline experiment and a buy-and-hold account over the same period | 2.4 | side-by-side report |

## Phase 3: market data and context

| # | Step | Depends on | Acceptance evidence |
|---|---|---|---|
| 3.1 | **owner:** cTrader read-only credentials; build the connector against offline fixtures first | — | fixture conformance tests, then a read-only live check |
| 3.2 | **owner:** one or two authorized news and economic-calendar sources | — | source register and licence check |
| 3.3 | Wire news and calendar events as labeled, untrusted tool outputs | 3.2 | provenance labels; prompt-injection tests |
| 3.4 | Computational market-structure tools (swing points, ranges, liquidity levels) as deterministic tools | — | unit tests on fixtures |

## Phase 4: risk and portfolio depth

| # | Step | Depends on | Acceptance evidence |
|---|---|---|---|
| 4.1 | Persistent protective orders (stop, take-profit) in the ledger venue, with gap and restart semantics | — | invariant and restart tests; only then accept `stop_loss` |
| 4.2 | Drawdown halt and correlation or currency exposure limits; circuit breaker wired to experiment termination | — | adversarial tests |
| 4.3 | Volatility-aware position sizing as a model-independent policy | 4.2 | tests |
| 4.4 | Short and margin semantics, only if research needs them | 4.1 | property tests for conservation and short PnL |

## Phase 5: strategy research workbench (RD-002 §15, §20.5)

| # | Step | Depends on | Acceptance evidence |
|---|---|---|---|
| 5.1 | **owner:** PineTS AGPL licensing decision | — | written decision |
| 5.2 | Sandboxed runtime for a validated subset of the library (no network, no filesystem, resource limits) | 5.1 | sandbox escape tests; per-file compatibility record |
| 5.3 | Promote a library strategy only with provenance verified (INTEGRITY.json), licence checked, causality check passed and walk-forward evidence | 5.2, Phase 1 | promotion record |
| 5.4 | AI strategy builder: the trading agent requests, the engineering agent implements (RD-002 §20.8) | 5.2 | review workflow |

## Phase 6: operations

| # | Step | Depends on | Acceptance evidence |
|---|---|---|---|
| 6.1 | **owner:** ThothOS hardware access; run soak and smoke on physical ARM64 | — | soak report from the device |
| 6.2 | Scoped, expiring tokens (read-only, experiment-control, admin) and rotation | — | auth tests |
| 6.3 | Event retention policy for experiments and ledger growth | — | migration and tests |
| 6.4 | Evolution engine and improvement requests (RD-002 §17) | 6.2 | — |
| 6.5 | Deployment controller (RD-002 §18) | 6.1 | — |

## Not planned

- Real-money execution of any kind.
- Using the TradingView widget's data as research input.
- Running imported strategy code outside a sandbox.
