# ATUM end-to-end review (owner summary)

**Date:** 2026-11-28 · **Reviewer and developer:** Claude Code · **Baseline:** `77061ea` (GitHub `main`) · **Work:** 17 stacked pull requests on Gitea `lord1egypt/atum` (#1 to #17), none merged yet.

This is the readable summary RD-002 §19.2 asks for. Details: [REPOSITORY-AUDIT.md](REPOSITORY-AUDIT.md) (findings register and how each was fixed), [TEST-EVIDENCE.md](TEST-EVIDENCE.md) (every command and its result), [DEPLOYMENT.md](DEPLOYMENT.md), [EXPERIMENTS.md](EXPERIMENTS.md), [PROVIDER-COMPATIBILITY.md](PROVIDER-COMPATIBILITY.md), [MCP-INTEGRATION.md](MCP-INTEGRATION.md), [ATUM-TRADING-PERSONA-PROMPTS.md](ATUM-TRADING-PERSONA-PROMPTS.md).

## 1. Executive summary

**At baseline, ATUM was not safe to run as a research tool.**
- The chat agent could place **real orders on Binance or Bybit** with no risk gate (G0-01).
- Risk checks passed when the risk engine was missing (G0-02).
- Balances were invented (G0-03).
- The simulator created money when selling assets it didn't hold (G0-04).
- The API had no authentication and accepted any origin (G0-09).
- Every tool of an external MCP server, including a broker's order tools, was handed to the model (G0-23).
- The dashboard showed made-up portfolio figures (G0-26).

**After the 17 PRs, the minimum RD-002 handoff works offline:**
- `docker compose up` starts a hardened, offline appliance with a persistent, exact, reconciled **fictional ledger**.
- Every order passes one **execution gateway** that can only reach ATUM's virtual venue.
- The API requires a token.
- **Autonomous experiments** run without chat messages. They are bounded by cycles, time and a token budget, can wake on price moves, use **versioned persona prompts**, and survive restarts safely.
- The dashboard shows only real data and lets you run experiments.
- Each claim here is backed by a test, a Docker smoke run or a headless-browser run (see TEST-EVIDENCE).

**The three most consequential remaining gaps:**
1. **No real research data or real model tested yet.** Read-only cTrader data, Streamable HTTP MCP, the OpenAI Responses API and any live model run all need your credentials and approval. Everything offline uses synthetic quotes and a scripted mock agent, so nothing says anything about trading skill yet.
2. **No strategy arena or scientific evaluation yet (G6).** The backtester is now causal (next-bar fills), but there is no comparison harness, no train/validation/held-out separation, and the strategy library is unaudited.
3. **The deployment controller, staging and evolution engine (G6F to G7) do not exist.** Releases are manual: develop on Gitea, then push to GitHub.

## 2. What changed, by area

| Area | Before | Now | PR |
|---|---|---|---|
| Real-money boundary | chat could reach `api.binance.com/api/v3/order` | only `VirtualVenue` adapters accept orders; external adapters denied in code | #2 |
| Risk | fail-open, $10k fake balance, NaN passed every limit | fail-closed, real balance, non-finite inputs rejected | #2 |
| Fictional accounting | float64, in memory, no spread or fees, sell without holdings minted cash | fixed-point 1e-8 SQLite ledger, append-only, idempotent fills, reconciliation, bid/ask and fees | #3, #6 |
| Concurrency | `SQLITE_BUSY` on concurrent writes (197/200 fills failed under load) | immediate transactions with busy timeout and pragmas on every connection | #10, #13 |
| API security | no auth, CORS `*`, JSON injection in errors, unbounded chat | bearer token (generated 0600 file), origin allowlist, encoded errors, bounded inputs | #4, #11, #13 |
| Backtests | filled at the same bar's close (look-ahead) | next-bar-open fills, intrabar stops, one cost model | #5 |
| Deployment | no Docker, no CI | distroless non-root image (~25 MB), hardened Compose, `.env.example`, CI workflow, smoke script, verified online backup and restore | #7 |
| Models | hardcoded endpoints, implicit OpenRouter, Gemini key in URL | configurable provider registry, no implicit OpenRouter, key in header, no redirects | #8 |
| MCP | all external tools exposed, no timeouts | default-deny allowlist, execution tools always blocked, deadlines, untrusted labels | #9 |
| Autonomy | agent ran only per chat message | persisted experiments, scheduled and price-triggered cycles, pause/resume/stop with cancellation, restart-safe, token budget | #10, #12, #16 |
| Agent context | sub-agent insights went nowhere; a random single venue in the prompt | insights reach the agent (aged, capped, labeled); all venues shown, fictional first | #14 |
| Personas | named only in the spec | 7 reviewed, hash-versioned prompts recorded per experiment | #17 |
| Dashboard | invented figures; blank on non-default port | real data or honest empty states, Runs tab, browser-tested | #13, #16, #17 |
| Accounts | none | read-only accounts API with reconciliation flag and formula-safe CSV export | #15 |

## 3. Gate status (PASS / FAIL / BLOCKED / NOT RUN)

Offline evidence only. "PASS (partial)" means the listed part passes and the rest of the gate is not built yet.

| Gate | Status | Evidence / remaining |
|---|---|---|
| G0 audit and baseline | PASS | REPOSITORY-AUDIT.md (29 findings), baseline logs |
| G1 virtual accounting, risk, security | PASS (offline) | gateway, ledger, auth and concurrency tests; external-execution denial tests |
| G2 Docker, config, offline workflow | PASS (amd64) | `scripts/smoke-offline.sh`; arm64 build NOT RUN; hosted CI NOT RUN |
| G2A clean onboarding / System Doctor | PASS (offline) | `atum doctor` (#19), READY in the container; invalid-config cases unit tested |
| G3 data and MCP | PASS (partial) | stdio and Streamable HTTP MCP hardened; five-server composition test; cTrader connector not built (credentials needed) |
| G4 model registry | PASS (offline) | Chat Completions, Responses, Anthropic, Gemini; prices and per-experiment token/USD caps; live providers BLOCKED (credentials) |
| G5 autonomous runtime | PASS (partial) | experiments, triggers, restart and stop; ten parallel sessions not yet demonstrated (limit is `experiments.max_running`) |
| G5D virtual accounts | PASS (partial) | several isolated accounts from config, read-only API with CSV export; archive/reset endpoints not built |
| G5H persona prompts | PASS (partial) | 7 versioned prompts; behavior comparison with real models NOT RUN |
| G5C five-server MCP | PASS (offline) | `TestFiveServerComposition` (3 stdio + 2 HTTP) |
| G5E/F/G, G5I/J | NOT RUN | not built |
| G6 evaluation | PASS (partial) | train/validation/held-out harness with baselines, CLI and API; no walk-forward re-fitting yet |
| G6A–G6M workbench, PineTS, strategy ensemble | NOT RUN | not built; PineTS needs an AGPL licensing decision |
| G7A security sweep | PASS (with residual risks) | docs/SECURITY-AUDIT.md: 11 fixes, secret scan clean, 0 JS advisories; govulncheck NOT RUN |
| G7 release, G7B–G7E, DR, deployment controller | NOT RUN | not built |

**Verdict (RD-001 criteria): NOT RESEARCH READY.** It is ready for owner review and offline experimentation, not for research conclusions. No profitability claim of any kind follows from this work.

## 4. Decisions that need you

1. **Review and merge order.** The PRs are stacked: #1 to #17, each based on the previous one. Merging them in order, or squash-merging #17, which contains all of them, into Gitea `main` is the simplest path. Then push `main` and a release tag to GitHub, following the Gitea-first workflow.
2. **The `openrouter/...` behavior change (#8).** Configs that use OpenRouter now need an explicit `providers:` entry. RD-002 requires this; tell me if you want a migration note instead.
3. **Credentials for the first live tests.** cTrader read-only (OAuth `accounts` scope), one model provider with a spend limit, and your MCP servers' tool names for `allow_tools`. None of these have been used or requested so far.
4. **PineTS licensing (AGPL-3.0).** Needed before any section-15 work. Options: keep it out, run it only as an isolated optional profile, or buy the commercial license.
5. **CI runner.** A Gitea Actions runner now runs on the laptop (docs/CI.md), and runs 16 and 17 passed. Moving it to ThothOS needs SSH key access there.

## 5. What not to build (and why)

- **No live-execution profile.** It is out of scope by mandate, and the gateway makes it unreachable.
- **No Redis, Postgres or Kubernetes.** SQLite with immediate transactions handles the current load; measure before changing.
- **No reuse of the TradingView widget data as research input.** It is third-party display data, not a licensed feed, and it also loads an external script into an otherwise offline dashboard; consider replacing it for full offline operation.

## 6. Recommended next steps, in order

1. Review and merge #1 to #17; tag `v0.2.0-research-alpha`; push to GitHub.
2. G6 minimum: a deterministic replay arena with train/validation/held-out windows, a no-trade baseline and cost-inclusive metrics, reusing the causal backtester.
3. G3: read-only cTrader connector, with offline fixtures first, then your credentials.
4. G4: Responses API, monetary budgets with prices, and per-experiment model selection.
5. G7A: a focused security sweep across all new surfaces.
