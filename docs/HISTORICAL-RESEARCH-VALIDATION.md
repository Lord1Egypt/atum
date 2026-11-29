# Historical research validation

**Date:** 2026-11-28 · **Code:** `internal/research` (`evaluate.go`, `science.go`), `internal/backtest` (`engine.go`, `data.go`) · **Branch:** `claude/pr4-remediation`.

This document describes what the offline evaluation infrastructure does, how each property is tested, and what it still cannot do. All tests use deterministic fixtures: hand-built price series, or a seeded random walk written to CSV for the CLI check. **No historical market data was fabricated or presented as real, and no result here is a trading-performance claim.**

## 1. Pipeline

1. **Data.** Two sources:
   - `backtest.DataLoader.LoadDataset` pages forward through exchange history in bounded windows. It rejects invalid or conflicting bars, drops still-open bars, reports gaps, and refuses incomplete ranges (`ErrIncomplete`).
   - `atum evaluate --csv` imports a local, approved dataset.

   Both produce a SHA-256 of the exact series.
2. **Windows.** Chronological train, validation and held-out windows (default 60/20/20). Each window starts flat with fresh capital.
3. **Runs.** Every candidate and both baselines (no-trade, buy-and-hold) run in every window with one cost model: taker fee, maker fee and slippage. Fills happen at the next bar's open.
4. **Metrics per run**, computed from the equity curve:
   - total return and maximum drawdown;
   - per-bar Sharpe, labeled as such;
   - annualized return, volatility and Sharpe (zero risk-free rate);
   - excess return over buy-and-hold in the same window;
   - a one-sided t-test of mean bar return > 0.
5. **Selection, on validation only.** A candidate is selected only if:
   - its validation return is positive; and
   - its p-value stays at or below the family-wise α (0.05) after a **Holm-Bonferroni correction across every candidate tried**.

   Otherwise no-trade is preferred, and the report says why.
6. **Held-out.** The held-out window is reported for every strategy, but never used for selection or walk-forward. For a selected strategy, held-out **cost sensitivity** is reported at 0×, 1×, 2× and 3× costs.
7. **Walk-forward.** Anchored (expanding) and rolling. The data *before* the held-out window is cut into 5 blocks (4 folds). Each fold selects the best positive-return strategy on its training block(s) and records the next block's out-of-sample return, against buy-and-hold. The compounded out-of-sample returns are reported.
8. **Causality.** Every strategy is re-evaluated on every k-th prefix, with the true future and two altered futures behind the prefix in memory. Any change in its signal is a look-ahead violation and is reported. The engine itself passes `candles[:i+1:i+1]`, so the future is not reachable through slice capacity.
9. **Manifest.** Every report records:
   - the source, symbol, timeframe, range, bar count and SHA-256;
   - bars per year and how that figure was derived;
   - that the evaluation is deterministic (no random numbers anywhere).

   Identical inputs produce byte-identical JSON reports.

## 2. Validation evidence

| Property | Test | Result |
|---|---|---|
| Windows chronological, non-overlapping; baselines in every window; deterministic report; hash changes with data | `TestWindowsBaselinesAndDeterminism` | PASS |
| Selection uses validation only; held-out losses are reported, not hidden | `TestSelectionUsesValidationOnly` | PASS |
| Costs are charged | `TestCostsAreCharged` | PASS |
| Bad input rejected; failed strategies recorded, not dropped | `TestEvaluateRejectsBadInput` | PASS |
| Holm-Bonferroni adjustment is correct | `TestHolmBonferroni` (known values) | PASS |
| Annualization (8,766 bars a year for 1h; 365.25 for 1d); a riskless curve gives no test statistic | `TestAnnualization` | PASS. This test found a real defect: floating-point noise had produced t ≈ 4×10¹³; variance below numerical precision now counts as zero |
| A small positive but insignificant winner is not selected | `TestInsignificantWinnerNotSelected` | PASS |
| Walk-forward folds are chronological and never reach the held-out window; anchored folds start at the beginning; cost sensitivity falls as costs rise; manifest is complete | `TestWalkForwardAndSensitivity` | PASS |
| Look-ahead detected, and blocked by the engine | `TestLookAheadDetectedAndBlocked`: a strategy that reads future bars through slice capacity is flagged, and makes no trade in the engine. With the engine's old slice expression it traded (demonstrated). The four built-in strategies show no violation | PASS |
| Historical loader: multi-page, deduplication, conflict, OHLCV validation, gaps, unclosed bars, venue isolation, dataset hash | `internal/backtest/data_range_test.go` (7 tests) | PASS |
| CLI end to end | `atum evaluate` on a seeded synthetic random walk (2,000 hourly bars) | Runs. No strategy selected (correct for a random walk); one positive validation return was rejected after correction across 4 trials; anchored and rolling walk-forward reported |

## 3. Known limitations

- **Annualization assumes 24/7 trading** unless `bars_per_year` is set. FX and equities need explicit values.
- **The normal approximation to the t distribution** is optimistic for very short windows (fewer than about 30 bars). The minimum window is 30 bars by default.
- **Bar returns are serially correlated** while a position is held, so t-tests overstate significance. Holm-Bonferroni controls the family-wise error across strategies, not this effect. A block bootstrap or Newey-West correction would be stronger and is on the roadmap.
- **Only the four built-in rule strategies can be evaluated.** They have no parameters, so walk-forward "training" is selection, not fitting. Once parameterized strategies exist, fitting must stay inside the training blocks.
- **No regime analysis yet.** There is no volatility or trend segmentation of results.
- **No approved real historical dataset** is in the repository. Evaluating real markets needs one, recorded through the loader or imported with its provenance.
- **Spot long-only execution:** no shorting, leverage, funding or financing costs.

## 4. How to reproduce

```bash
go test -race -count=1 ./internal/research/ ./internal/backtest/
go run ./cmd/atum evaluate --csv your-approved-data.csv --symbol BTC/USDT --timeframe 1h --out report.json
```

The report's `manifest.sha256` identifies the dataset. Re-running with the same CSV and binary gives an identical report.
