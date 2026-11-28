# Autonomous experiments

An experiment lets an agent work on a fictional account **without a chat message for every step**. You start it once. ATUM then runs bounded agent cycles on a schedule until a limit is reached, you pause or stop it, or it fails. Every cycle goes through the same tools and the same execution gateway as chat, so an experiment has no authority that chat lacks.

## API

All routes require the bearer token.

| Method and path | Purpose |
|---|---|
| `POST /api/v1/experiments` | Create (`created` state). The body is a spec; unknown fields are rejected. |
| `GET /api/v1/experiments` | List all experiments, newest first |
| `GET /api/v1/experiments/{id}` | State: `status`, `reason`, `cycles`, `consecutive_failures`, timestamps |
| `GET /api/v1/experiments/{id}/events?after=<seq>&limit=<n>` | Lifecycle and cycle events: trigger, tools used, decision text, model, duration |
| `POST /api/v1/experiments/{id}/start` or `/resume` | From `created` or `paused` to `running` |
| `POST /api/v1/experiments/{id}/pause` | `running` to `paused`; an in-flight cycle is cancelled |
| `POST /api/v1/experiments/{id}/stop` | Any active state to `stopped` (final); an in-flight cycle is cancelled |

Spec:

```json
{
  "name": "btc-observe",
  "objective": "Observe BTC/USDT; act only on evidence, otherwise abstain",
  "venue": "paper",
  "symbols": ["BTC/USDT"],
  "interval_seconds": 60,
  "max_cycles": 60,
  "max_minutes": 60,
  "max_tokens": 200000,
  "trigger_move_pct": 1.0
}
```

`venue` must be an ATUM virtual venue. Limits: interval of at least 5 s, `max_cycles` up to 10,000, `max_minutes` up to 7 days. Defaults are 60 s, 60 cycles and 60 minutes. `experiments.max_running` (default 2) caps concurrently running experiments.

## Behavior

- **Cycle contract.** Each cycle gives the agent a compact task: the objective, the fictional account, the authorized symbols, the cycle number and its limit, the allowed decisions (observe, investigate, maintain, reduce or close, propose an order, abstain), and an explicit statement that abstaining is correct when there is no evidence. History is not replayed, which keeps token use bounded.
- **Event triggers.** With `trigger_move_pct` above 0 (allowed range 0.05 to 50), ATUM checks prices deterministically, without a model call, about every 5 s between cycles. If any authorized symbol has moved at least that much since the price observed after the last cycle, the next cycle starts early. Early triggers are debounced: at least a quarter of the interval (and 5 s) must pass. Each cycle event records its trigger (`start`, `scheduled`, or `price_move: BTC/USDT +1.20% since last cycle`), and the agent's task contract states it.
- **Token budget.** `max_tokens` (default 200,000, maximum 50,000,000) is a hard cap on the model input and output tokens the provider reports. Usage is added after every cycle, and once the cap is reached no new cycle starts; the status becomes `completed`, with "token budget exhausted" as the reason. If a provider reports **no usage**, the experiment is paused, because unknown usage is never treated as free. A cycle that fails partway may have used tokens that were not reported; those are not counted, and 3 failures end the run. The cap is enforced between cycles, so the cycle that crosses it is the last one; there is no reservation before dispatch yet.
- **Cost budget.** `max_cost_usd` (up to 10000) is a hard spend cap: reported input and output tokens times the model's configured `price_input_per_mtok` and `price_output_per_mtok`. Creating an experiment with a cap fails if pricing is unknown. Before each cycle, the previous cycle's cost is reserved; if spent plus reserved reaches the cap, the experiment completes with "cost budget reached". The scripted mock agent costs $0.
- **Bounds.** Each cycle times out after 5 minutes. The experiment completes at `max_cycles` or `max_minutes`. After 3 consecutive cycle failures it moves to `failed` instead of retrying forever.
- **Cancellation.** Pause and stop cancel the in-flight cycle. The execution gateway rejects orders from a cancelled context, so a stopped experiment cannot place a late order. A cancelled cycle is not counted.
- **Restart safety.** At startup, any experiment still marked `running` (after a crash) becomes `paused` with the reason "server restarted; resume explicitly". On a clean shutdown, running experiments are also paused. Nothing resumes on its own.
- **Audit.** Operator actions are written to the audit log, and every cycle and lifecycle change is stored in `experiment_events`.

## Current limitations (G5 part 1)

- Only price-move triggers exist. Closed-candle, position-change and news/calendar triggers are not implemented yet.
- One experiment uses the server's single configured model. Per-experiment model and provider selection, monetary budgets with prices, reservations before dispatch, and per-experiment accounts are later gates (G4, G5-D).
- The dashboard does not yet show experiments; use the API.
