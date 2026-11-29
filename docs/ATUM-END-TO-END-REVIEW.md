# ATUM end-to-end review (owner summary)

**Date:** 2026-11-28 · **Developer and reviewer:** Claude Code (self-assessment; independent re-review required) · **Branch:** `claude/pr4-remediation`, based on `e7d9a910`.

> **Update (second review round).** The reviewer's R01–R07 corrections are in [FINAL-REMEDIATION-REPORT.md](FINAL-REMEDIATION-REPORT.md), with a [capability matrix](RESEARCH-CAPABILITY-MATRIX.md), [historical research validation](HISTORICAL-RESEARCH-VALIDATION.md) and a [roadmap](RESEARCH-READINESS-ROADMAP.md). Go 1.26.11 is owner-approved. Correction: GitHub run 46196680350 had 5 Actions jobs plus the external GitGuardian check, not six CI jobs.

This is the readable summary RD-002 §19.2 asks for. Details:
- [FULL-REPOSITORY-AUDIT.md](FULL-REPOSITORY-AUDIT.md): the audit report.
- [AUDIT-FINDINGS.json](AUDIT-FINDINGS.json): every finding, with tests and commits.
- [REQUIREMENTS-TRACEABILITY.md](REQUIREMENTS-TRACEABILITY.md): RD-002 requirement by requirement.
- [TEST-EVIDENCE.md](TEST-EVIDENCE.md): commands and exit codes.
- [SECURITY-AUDIT.md](SECURITY-AUDIT.md), [PERFORMANCE-REPORT.md](PERFORMANCE-REPORT.md), [RELEASE-READINESS.md](RELEASE-READINESS.md).

## 1. Where the history stands

| Item | Revision | Notes |
|---|---|---|
| GitHub `main` | `77061ea` | the original baseline |
| GitHub PR #4 (`research-alpha` → `main`) | `e7d9a910`, 30 commits above `main` | open; reviewed independently: **request changes** |
| Gitea `main` | `e7d9a910` | fast-forwarded to the same commit; Gitea PRs #1 to #27 (the stacked reviews of those 30 commits) still show as open in the Gitea UI |
| Remediation | `claude/pr4-remediation` on Gitea (PR #28), pushed to GitHub `research-alpha` to update PR #4 | this document describes its final state |

The earlier version of this document said "17 stacked pull requests, none merged". That was true when it was written. The stack later grew to 27 Gitea PRs (30 commits) and became GitHub PR #4.

## 2. Executive summary

**The independent review of PR #4 was right.** Behind passing CI, PR #4 had serious defects:
- Budgets could be overshot inside a cycle.
- Experiments could read and trade each other's accounts, because limits lived only in the prompt.
- Pausing and resuming could run two workers at once.
- Stop-losses were used to size risk although nothing enforced them.
- The risk check and the fill used different quotes.
- The daily loss limit never triggered.
- The historical loader re-fetched the latest bars instead of the requested past.

**This remediation fixes all of these.** Each fix has a regression test, and several tests were shown to fail on the old code. The audit found and fixed more problems along the way:
- Gemini orders replayed the first fill on every later run.
- Sub-agents spent model tokens with no budget.
- MCP servers received every secret in ATUM's environment.
- The dashboard ran a third-party script next to the operator token and showed random candles.
- The Go toolchain was out of upstream support, with a reachable vulnerability.

**What has not changed: ATUM is not research ready.** Everything is still tested offline: synthetic quotes, recorded provider responses and a scripted mock agent. No real model, live market data or ARM64 device has been used. Nothing here says anything about trading skill or profitability.

## 3. What a research run now guarantees (offline-tested)

- **Spending.** No provider request is sent unless its worst case fits the token and dollar budget. That includes every tool iteration and every sub-agent call. Unknown or missing usage pauses the run instead of counting as free.
- **Isolation.** A run can touch only its own fictional account and authorized symbols, enforced in the tool layer. Its prompt omits other accounts, shared memory and sub-agent insights.
- **Lifecycle.** One worker per experiment at any time. Stale workers cannot write, and restarts pause experiments and charge outstanding reservations.
- **Persistence.** A database failure stops the run (fail closed) instead of losing accounting.
- **Orders.**
  - Only ATUM's virtual venues accept orders.
  - The fill uses exactly the quote the risk check approved.
  - Orders with a stop-loss are refused, because no venue holds protective orders.
  - The daily-loss limit counts realized losses and open losses.
  - Idempotency keys are unique per run.
- **Data.** Historical loads page correctly, reject bad bars and duplicates, report gaps, and fail rather than return a partial range as complete. Every price says where it came from (OBSERVED, SYNTHETIC, REPLAY, SIMULATED).
- **Dashboard.**
  - No third-party code.
  - Strict CSP.
  - The token stays in the tab session and never goes into a URL; WebSockets use 30-second single-use tickets.
  - No invented figures.

## 4. Gate status

| Gate | Status |
|---|---|
| Offline development | PASS |
| Offline fictional research foundation | PASS with documented limits (spot long-only, market orders only, no protective orders, no per-experiment memory namespace, single operator token) |
| Historical research | NOT READY (no walk-forward or multiple-testing control; Sharpe per bar; live range endpoints untested) |
| Real-model research | BLOCKED (credentials and your authorization) |
| ARM64 | PARTIAL (cross-build and emulated run only) |
| Public network | NOT READY |
| RD-002 G6A–G6D, G7, sections 17–18 | NOT RUN or BLOCKED (see REQUIREMENTS-TRACEABILITY.md) |

## 5. Decisions that need you

1. ~~Go toolchain.~~ Approved: Go 1.26.11.
2. **Third-party secrets in history.** Two imported strategy files contained an Alpha Vantage key and four webhook signal tokens. I redacted them in the tree, but they remain in git history. Purging them needs a history rewrite, which is your call, before any public release.
3. **Credentials for the first live tests.** These remain:
   - cTrader read-only access.
   - One model provider key with a spend limit.
   - MCP tool names, ideally with read-only credentials.
4. **PineTS licensing (AGPL-3.0)**, before any section 15 work.
5. **ThothOS access** for a physical ARM64 test.
6. **Merge, tag and release** remain yours, after independent re-review.

## 6. Recommended next steps

1. Independent re-review of this branch (instructions in FULL-REPOSITORY-AUDIT.md §10).
2. Historical research gate: walk-forward windows, multiple-testing control, annualized and benchmark-relative metrics, dataset manifests stored with each report.
3. A first real-model run under a small dollar cap on one fictional account, after you approve a provider.
4. A soak test (hours, ten experiments, injected outages) and a physical ARM64 run.
