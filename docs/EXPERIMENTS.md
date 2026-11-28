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
- **Token budget.** `max_tokens` (default 200,000, maximum 50,000,000) is a hard cap on model input plus output tokens, enforced **before every provider request**, including every tool-call iteration inside a cycle. Each request first reserves an upper bound (request body bytes + 256 input tokens, plus the configured `agent.model.max_tokens` output tokens) in the database with a single guarded update, so concurrent requests cannot exceed the cap; a request that does not fit is not sent and the experiment completes with "budget would be exceeded by the next provider request". After the response the reservation is replaced by the reported usage. A failed, cancelled or unreadable request is charged its full reservation, because the provider may have billed it. If a provider reports **no usage**, or usage above the reserved bound, the full reservation is charged and the experiment pauses ("provider spending could not be determined"); resuming acknowledges that. Reservations left by a crash are charged in full at restart. `agent.model.max_tokens` must be set (> 0), otherwise requests are refused because no bound exists.
- **Cost budget.** `max_cost_usd` (up to 10000) is a hard spend cap computed with the model's configured `price_input_per_mtok` and `price_output_per_mtok`, reserved per request exactly like tokens. Prices must be known, finite and non-negative when the experiment is created and when it starts. The scripted mock agent makes no provider request and costs $0. The cap is only as accurate as the configured prices and the provider's usage reports; categories a provider bills but does not report cannot be seen.
- **Bounds.** Each cycle times out after 5 minutes. The experiment completes at `max_cycles` or `max_minutes`. After 3 consecutive cycle failures it moves to `failed` instead of retrying forever.
- **Cancellation.** Pause and stop cancel the in-flight cycle. The execution gateway rejects orders from a cancelled context, so a stopped experiment cannot place a late order. A cancelled cycle is not counted.
- **Restart safety.** At startup, any experiment still marked `running` (after a crash) becomes `paused` with the reason "server restarted; resume explicitly". On a clean shutdown, running experiments are also paused. Nothing resumes on its own.
- **Audit.** Operator actions are written to the audit log, and every cycle and lifecycle change is stored in `experiment_events`.

## Current limitations (G5 part 1)

- Only price-move triggers exist. Closed-candle, position-change and news/calendar triggers are not implemented yet.
- One experiment uses the server's single configured model; per-experiment model selection is a later gate. Each run is confined to its venue and symbols by the tool layer (other accounts, unauthorized symbols and global alert changes are refused), and its prompt excludes other accounts, shared trade memory and sub-agent insights. Sub-agent inference has its own durable daily budget (`agent.sub_agent_max_tokens_per_day`, default 100,000).
- The dashboard does not yet show experiments; use the API.
