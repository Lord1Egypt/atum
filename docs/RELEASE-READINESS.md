# ATUM release readiness

**Date:** 2026-11-28 (second remediation round) · **Branch:** `claude/pr4-remediation` · **Assessed by:** Claude Code, the developer of the changes. This is a self-assessment, not independent approval.

The six gates below are separate. Passing one says nothing about the others, and no gate covers profitability or trading skill.

| # | Gate | Result | Basis | What it still needs |
|---|---|---|---|---|
| 1 | Offline development readiness | **PASS** | Go race suite, repeated concurrency runs, CLI 47/47, plugins 158/158, dashboard build, headless browser, Docker smoke, 45-minute soak with restart and restore, scanners clean (TEST-EVIDENCE.md) | — |
| 2 | Offline fictional research foundation | **PASS (offline, documented limits)** | Fail-closed tool capabilities, one authoritative risk evaluation, budgets on every inference path, run fencing up to order placement, durable accounting, provenance labels | Limits: spot long-only, market orders only, no protective orders, single operator token |
| 3 | Historical research readiness | **NOT READY: infrastructure complete, no approved data** | Walk-forward (anchored and rolling), Holm-Bonferroni selection, annualized and benchmark-relative metrics, cost sensitivity, causality checks, dataset manifests (HISTORICAL-RESEARCH-VALIDATION.md) | An owner-approved historical dataset; autocorrelation-robust significance; regime analysis; live range endpoints tested |
| 4 | Real-model fictional-account research | **BLOCKED (owner)** | Budgets (per request, per experiment, global daily, sub-agent) tested with protocol fixtures | A provider key with a provider-side spend limit and your authorization to spend |
| 5 | ARM64 deployment | **PARTIAL** | linux/arm64 cross-build and vet; arm64 image builds and serves under QEMU emulation; arm64 CI job | Physical ThothOS hardware (not run) |
| 6 | Public-network deployment | **NOT READY** | — | Scoped, expiring tokens; TLS; rate limiting; history cleanup of third-party secrets (R07) |

## Unresolved findings

- **R07 / N12 (open):** third-party credentials in git history. Your authorization is needed for notification and a history rewrite.
- **A11 / R05 (partial):** external MCP read-only behaviour rests on your attestation.

## Recommendation

**GO FOR INDEPENDENT RE-REVIEW** of the remediation. This is not a go for merge, release, public deployment or real-model research.
