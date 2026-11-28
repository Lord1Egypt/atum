# Strategy evaluation (train / validation / held-out)

`internal/research.Evaluate` compares strategies under controlled, reproducible conditions on the causal backtest engine (next-bar-open fills, intrabar stops, shared costs).

- **Windows.** Candles are split chronologically into train, validation and held-out windows (default 60/20/20). Each window starts flat with fresh fictional capital.
- **Baselines.** `baseline:no_trade` and `baseline:buy_and_hold` run in every window.
- **Selection.** Only validation counts. The selected strategy is the one with the highest validation return after costs, and it must beat no-trade (0%). Its held-out run is the out-of-sample estimate. Held-out results of the other strategies are shown but never used to choose.
- **Reproducibility.** The report includes the SHA-256 of the exact candles, the configuration, the fill model and the costs. The same inputs give a byte-identical report. Every run is kept, including failures.

## Use

```bash
# Offline, from a candle file (timestamp,open,high,low,close[,volume];
# timestamp is RFC 3339 or Unix ms; rows strictly increasing; bad rows are errors)
atum evaluate --csv btc_1h.csv --symbol BTC/USDT --timeframe 1h --strategies momentum,rsi --out report.json

# From a configured exchange (read-only candles), via the API
POST /api/v1/research/evaluate
{"symbol":"BTC/USDT","exchange":"binance","timeframe":"1h","days":180,"strategies":["momentum","rsi"]}
```

Built-in strategies: `rsi`, `momentum`, `meanrevert`, `macd_cross`. Unknown names are errors. Before this change a misspelled name silently ran the RSI strategy.

**Sample run, 2026-11-28 (synthetic up-trending CSV):** neither `momentum` nor `rsi` traded. RSI(14) never fell below 30, which matches an independent Wilder RSI calculation (range 35.2 to 86.5). No strategy was selected; no-trade was preferred. This is the expected, honest outcome for that data.

## Limits

- One symbol per evaluation, and no walk-forward re-fitting (no strategy has fitted parameters yet).
- Indicators warm up inside each window, so the first bars of each window cannot trade.
- No multiple-testing correction. Comparing many strategies inflates the best validation result, so judge the held-out run.
