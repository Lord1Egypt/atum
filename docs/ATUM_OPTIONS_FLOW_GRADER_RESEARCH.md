# ATUM Research Note — US Equity Options, Order Flow and Nightly Grading

**Date:** 2026-12-09  
**Status:** Research proposal; independent review pending. Not an implementation, performance claim, or release authorization.  
**Baseline:** [77061ea](https://github.com/Lord1Egypt/atum/commit/77061eab9a27ce92ddee70e523ae40c69356ba05).  
**Scope:** US-listed equity and ETF options; historical replay and ATUM-local fictional execution only.  
**Review:** Codex, independent/report-only. Implementation by the designated developer after maintainer authorization under [AGENTS.md](../AGENTS.md).

## 1. Abstract and research question

Investigate whether a supervised opportunity-ranking model, retrained after completed market sessions, improves out-of-sample results over deterministic options-flow signals. The architecture separates collection, grading, eligibility, sizing, virtual execution and exit management. The experiment must measure incremental value after realistic costs, not reproduce a social-media profit target.

Hypothesis H1: a causal grader improves net fictional expectancy and risk-adjusted outcomes versus the same candidate generator without learned grading. H0: the grader adds no reliable incremental value. An unsuccessful experiment is a valid outcome.

## 2. Motivation and evidence limits

A social-media demonstration labeled REPLAY shows stock ticker call/put candidates, a flow bot, variable percentage returns, and a staged dashboard. The creator states that only the grader model is retrained nightly after the trading day. This suggests conventional US equity options rather than binary options. It does not establish the actual contract expirations, strike selection, broker, data vendor, model type, training method, fill realism or profitability. The displayed P&L and win rate are unverified replay claims; do not use them as targets, labels, benchmarks or grounds for a trading decision.

## 3. Instrument mechanics

A conventional call grants its holder the right to buy the underlying at the strike; a put grants the right to sell, subject to contract terms and expiration. Its traded premium changes with the underlying, time remaining, volatility, rates and other inputs. A typical unadjusted US equity contract represents 100 shares; use provider-confirmed deliverables and multiplier, never assume that adjusted contracts use 100.

For a fictional long position closed before expiry, net P&L = contracts × multiplier × (exit premium − entry premium) − total modeled costs. For example, one synthetic 100-share contract bought at 1.00 and sold at 1.40 yields 40 USD gross, not 0.40 USD. Long-option premium can be lost in full. Exercise/assignment and settlement obligations are different from premium P&L; American-style options may be exercised before expiry.

Binary options generally pay a predetermined amount or nothing based on a yes/no condition, unlike conventional calls and puts. Binary options are out of scope. See [OCC options disclosure](https://www.theocc.com/company-information/documents-and-archives/options-disclosure-document) and [SEC binary options definition](https://www.investor.gov/introduction-investing/investing-basics/glossary/binary-options).

Initial scope: single-leg long calls/puts on a small explicitly configured universe of liquid US equity/ETF instruments; close before expiry under a specified simulation policy. No uncovered short options, leverage, multi-leg orders, 0DTE, automatic exercise, assignment or physical settlement until separately modeled and reviewed. If a position cannot be closed at the cutoff because quotes are missing, retain unresolved exposure and report a failed/incomplete run, never invent a fill. These are experiment constraints, not investment recommendations.

## 4. Provider landscape and data feasibility

Public provider documentation inspected 2026-12-09; capabilities, access, pricing and licenses may change. No provider account, credentials, subscriptions or endpoints were tested. Broker paper environments are included for comparison only; ATUM must not route orders to any broker, including paper endpoints.

| Provider | Documented capabilities | Limits and ATUM applicability |
|---|---|---|
| Alpaca | Options market data API, chain snapshots, historical trades/quotes/bars, REST/streaming, free Paper Only signup; options enabled by default in paper | Historical options coverage starts February 2024. Basic indicative quotes are derived, not actual OPRA quotes, and indicative trades are delayed/derived. OPRA requires an eligible subscription. Verify account-specific options entitlements and licensing; free data is not evidence-grade consolidated flow. Candidate for read-only schema/fixture integration. |
| Interactive Brokers (IBKR) | TWS and Web APIs, market data, paper simulator | Market data permissions, subscriptions and pacing apply; paper fills and order types have limitations. Current API data FAQ restricts creating/distributing derived works from API data; treat model training and redistribution as blocked unless permitted in writing. Do not attach brokerage-enabled credentials to ATUM. |
| Tradier | REST options chains, quotes, Greeks, production streaming, sandbox and MCP offering | Sandbox quotes delayed 15 minutes; sandbox Greeks and delayed streaming unavailable; expired-option history unavailable. Personal tokens can grant full account access; reject credentials with execution authority under current ATUM policy. Not adequate alone for historical expired-contract replay. |
| tastytrade | Options instruments/chains and sandbox API | Sandbox documentation describes synthetic fills and unavailable REST market data; do not infer real performance from sandbox results. Verify production data entitlement, permitted use and safe read-only access before integration. |
| Unusual Whales | Specialist options-flow data, trades, quotes, Greeks/IV, dark pool and MCP; historical full-tape products | Useful candidate for research-grade flow, subject to paid access, historical coverage and license. Vendor buy/sell and sentiment tags are inferred features, not ground truth. No purchase, credential use or data redistribution authorized. |

Primary sources:
- [Alpaca historical options](https://docs.alpaca.markets/us/docs/historical-option-data), [market data plans](https://docs.alpaca.markets/us/docs/about-market-data-api), [paper environment](https://docs.alpaca.markets/us/docs/paper-trading), [options capabilities](https://docs.alpaca.markets/us/docs/options-trading).
- [IBKR API](https://www.interactivebrokers.com/campus/ibkr-api-page/webapi-doc/), [paper limitations](https://www.interactivebrokers.com/campus/glossary-terms/paper-trading-account/), [market data usage FAQ](https://www.interactivebrokers.com/docs/market-data/faq).
- [Tradier market data](https://docs.tradier.com/brokerage-api/market-data), [environment/token constraints](https://docs.tradier.com/brokerage-api/getting-started), [FAQ](https://docs.tradier.com/brokerage-api/overview/faq).
- [tastytrade sandbox](https://developer.tastytrade.com/docs/sandbox/).
- [Unusual Whales API](https://unusualwhales.com/public-api), [historical data products](https://unusualwhales.com/data_shop).

**Decision:** Start with synthetic and legally usable recorded fixtures. Evaluate Alpaca for read-only data access first; assess genuine timestamped OPRA trades/quotes or another licensed source before claiming order-flow results. Do not silently substitute indicative quotes, underlying stock bars or model-generated options prices for actual options execution evidence. If suitable data is unaffordable, unavailable or not licensed for training, report BLOCKED and continue offline. Zero new paid subscriptions by default. Do not publish raw licensed feeds or private account material in this public repo.

## 5. Architecture — extend the existing ATUM core

Preserve Go, SQLite/WAL, React/TypeScript, the existing virtual risk/execution gateway and agent-role boundaries. Read [RD-002 v1.5](ATUM_IMPLEMENTATION_REQUIREMENTS_v1.5.md) and [SECURITY.md](../SECURITY.md). No general-purpose broker order adapter, new live mode, arbitrary model-generated code, or execution credentials.

```text
Read-only licensed observations / offline fixtures
                    |
             Listener + normalization
                    |
         deterministic candidate generator
                    |
             Grader (frozen model)
                    |
        Filter (data quality + policy)
                    |
        Sizer (bounded virtual exposure)
                    |
         ATUM local risk/execution gate
                    |
        Fictional ledger + exit manager
                    |
       outcomes + as-of feature snapshots
                    |
        offline nightly training worker
                    |
      validation / review / model registry
                    |
         approved frozen model version
```

- Listener: ingest time-stamped trades, quotes, underlying observations, contract metadata and session status. Deduplicate, reorder within a bounded window, preserve source/arrival timestamps and detect gaps.
- Candidate generator: deterministic, versioned rules for unusual premium/size, volume relative to prior observed baseline, quote-relative trade classification and context. Do not infer buyer intent or opening/closing status from prints alone; multi-leg trades may defeat naive direction labels.
- Grader: predict calibrated probability of positive net fictional return at a predeclared horizon, or rank expected net return; abstain on missing or out-of-distribution data. Output score, uncertainty, feature/version IDs and evidence. Never emit executable instructions or decide authorization.
- Filter: validate instrument, quote freshness, spread, liquidity, allowed session, model/data availability and fixed research policy. Missing inputs fail closed.
- Sizer: deterministic bounded fractional/absolute virtual risk budgets; reserve full premium plus costs; no loss chasing, martingale or automatic risk-limit edits.
- Executor: existing ATUM-local virtual fills only, with instrument-aware decimal accounting, idempotency and transaction atomicity. Independent risk policy overrides all scores.
- Exit manager: predefined causal exit conditions, hard exposure and duration bounds, no unsupported expiry/settlement, deterministic behavior during inference outage.

For an initial inspection, relevant existing paths at the pinned baseline include `internal/adapter/`, `internal/backtest/{data,engine,portfolio,strategy}.go`, `internal/risk/`, `internal/strategy/{arena,optimizer}.go`, `internal/agent/` and `internal/database/`. Paths are discovery pointers, not evidence that an options implementation exists. Verify current interfaces and actual route enforcement before proposing changes. Use a narrow read-only market-data interface and isolated opt-in worker only if necessary.

## 6. Dataset contract and feature engineering

Record provider/license, immutable dataset hash, source/event/arrival/availability timestamp in UTC, session calendar (America/New_York, DST, holidays, early close), contract identity/root/underlying, expiry, strike, call/put, exercise style, multiplier/deliverable, bid/ask and sizes, trade price/size/condition, underlying quote, quote age, and sequence IDs. Separate event time from when the observation was actually available. Capture corrections/cancellations; never rewrite previously available information with hindsight. Retain expired contracts and point-in-time universe membership to avoid survivorship bias. Reject or explicitly model splits, adjusted contracts, halts, missing quotes, locked/crossed markets and sparse data.

Candidate features: premium notional, rolling relative volume, spread in dollars/percent, trade size, quote-relative aggressor estimate with unknown category, moneyness, days/time to expiry, underlying returns/realized volatility, as-of IV/Greeks, prior-published open interest, and session/regime features. Greeks and implied volatility are model estimates; record their provenance. Missing fields remain missing, not invented zeroes. Daily open interest may be stale; use its publication/availability time rather than treating end-of-day numbers as intraday knowledge.

## 7. Nightly training protocol

Use a simple auditable baseline (regularized logistic regression) before tree boosting or neural models. If a Python trainer is warranted, keep it isolated from Go and privilege boundaries; evaluate ONNX export for CPU inference only after numerical parity and dependency review. No GPU requirement for the first experiment. Do not mandate LLM fine-tuning or RL. The grader learns only from eligible historical observations and fully matured outcome labels, not from unreconciled same-day positions.

1. Finalize market-session data and reconcile fictional outcomes; late/incomplete data prevents promotion.
2. Build point-in-time features and labels using the declared execution/exit assumptions; label all eligible replay candidates where outcomes are observable, not just trades selected by the current grader. Record missing/censored cases.
3. Use expanding or rolling chronological training windows. Fit preprocessing on training only. Purge overlapping label intervals and embargo boundaries as needed. No random row splits across related contracts or adjacent observations.
4. Tune only within chronological development/validation folds; retain a sealed final holdout and evaluate competing models on identical candidate sets, data, initial balances, costs and risk limits.
5. Compare frozen incumbent versus challenger under the same prospective shadow protocol; report calibration, performance and uncertainty, including negative results and no-trade cases.
6. Register dataset/feature/code hashes, training cutoff, hyperparameters, seed, model artifact hash, inference runtime and metrics. Require independent evidence and maintainer approval before promotion; atomically select version, retain previous approved model, and rollback on validation or runtime failures. Nightly training does not imply nightly production replacement.

## 8. Scientific replay and evaluation

Use actual historical contract bid/ask and size where legally available. Simulate entry no earlier than the first eligible quote after signal availability plus declared latency, with conservative ask-side long entry and bid-side exit; do not assume mid-price fills. Apply displayed size/participation constraints, fees, spread, slippage, partial fills, cancellations, no-fill conditions and stale quotes. Stress costs and latency and explicitly distinguish assumptions from market facts. With indicative data, limit conclusions to schema/pipeline feasibility. Underlying-only Black-Scholes or other synthetic scenarios may test invariants but cannot prove executable options returns.

Comparison arms: no trade; deterministic candidates without learned scoring; simple fixed flow score; frozen learned grader; nightly walk-forward grader. Use identical capital, risk budgets and fill assumptions. Separate grading improvements from sizing and exit improvements by ablation.

Metrics: net fictional P&L and return, average gain/loss, expectancy, profit factor, equity maximum drawdown including open positions, turnover/costs, trade count, exposure, fill/no-fill/reject rate, calibration (Brier score/log loss), ranking quality, latency and training/inference cost. Report denominator, sample size, regimes and date windows. Win rate alone is insufficient; 365 replay trades are not 365 independent observations. Quantify serial dependence and clustered candidates using block bootstrap or appropriate robust methods; account for multiple model/strategy comparisons. Predeclare acceptance criteria before opening holdout; insufficient evidence means inconclusive, not PASS. No profit guarantee or external execution.

## 9. Implementation phases and acceptance gates

| Phase | Deliverable | Required evidence |
|---|---|---|
| P0 | Read-only Codex feasibility review | Pinned base/head, existing capabilities vs gaps, provider entitlement/licensing plan, prioritized P0–P3 findings, explicit BLOCKED/NOT RUN |
| P1 | Instrument schema and deterministic fixtures | Contract multiplier/tick/decimal, session calendar, expired/adjusted metadata, timestamp/duplicate/stale-data regression tests |
| P2 | Local options accounting and replay | Synthetic expected P&L, fees, exposure reservation, partial/no fills, concurrency/idempotency, restart/rollback and denied external order tests |
| P3 | Read-only observation adapter | Approved data-only access verified independently; fail closed on auth, rate limit, disconnect, malformed or stale input; no hidden billing or order routes |
| P4 | Baselines and grader | Causal dataset checks, chronological folds, leakage canaries, frozen version, reproducible results, calibration and deterministic risk override |
| P5 | Nightly training/review | Shadow comparison, sealed holdout, registry/rollback, bounded resources, failure behavior and no unattended promotion |

All phases require applicable existing CI and regression gates, not completion percentages. Use repository-defined `make test` (Go race tests), `make build`, and `make lint` when available, plus targeted deterministic fixtures and actual command output. Verify affected dashboard/CLI contracts if changed. No automatic merge/deploy or external order requests. Preserve all research failures and report unavailable checks honestly.

## 10. Codex handoff — first review (read-only)

Review this document against the actual repository revision and controlling requirements. Do not implement, edit, push, merge, deploy, purchase data, create brokerage accounts, use secrets or execute orders. Identify exact Go interfaces, data/ledger constraints, risk boundaries, API/worker and storage integration points. Check whether the existing instrument representation can correctly account for strike, expiry, multiplier, premium, exercise style and deliverable. Distinguish verified implementation from aspirations in docs.

Return:
1. Reviewed base/head and files inspected.
2. Actionable design/correctness/security/data findings (P0–P3 with file/line and evidence); separate pre-existing issues.
3. Provider/data feasibility and the smallest safe staged implementation plan, with prerequisite and cost blockers.
4. Specific proposed regression/acceptance tests and required artifacts; actual checks labeled PASS/FAIL/BLOCKED/NOT RUN.
5. A go/no-go for **offline fictional research only**, with unresolved questions for the maintainer. Stop after reporting; no code changes.

The maintainer's proposed Saturday restart is a planning checkpoint, not an execution deadline or authorization to bypass gates. The first Saturday after the date of this note is 2026-12-12. Market-session work follows the relevant exchange calendar, not the AI subscription reset.

## 11. Current evidence status

- Repository policy and relevant paths: inspected at the recorded baseline.
- Provider public documentation: inspected; account-specific access, fees and redistribution/training permissions not tested.
- Video strategy identification: plausible inference, not verified.
- Options implementation, data ingestion, model training, backtests, and runtime gates: NOT RUN.
- Historical strategy profitability: unproven.
- Next action: independent Codex review of this proposal, then an explicitly approved, narrowly scoped offline research PR.
