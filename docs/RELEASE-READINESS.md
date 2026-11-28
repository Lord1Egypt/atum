# ATUM release readiness

**Date:** 2026-11-28 · **Branch:** `claude/pr4-remediation` (base `e7d9a910`) · **Assessed by:** Claude Code, the developer of the changes. This is a self-assessment. It is not independent approval.

The six gates below are separate. Passing one says nothing about the others, and no gate covers profitability or trading skill.

| # | Gate | Result | Basis |
|---|---|---|---|
| 1 | Offline development readiness | **PASS** | Go race suite (645 tests, 33 packages), dashboard build, CLI 47/47, plugin runtime 158/158, Docker offline smoke, headless-browser check: all exit 0 on this branch. See TEST-EVIDENCE.md. |
| 2 | Offline fictional research foundation | **PASS (offline, with documented limits)** | Hard per-request budgets, enforced experiment scope, generation fencing, fail-closed persistence, single-quote authorization, daily-loss enforcement and provenance labels, each with regression tests. Limits: spot-like long-only accounting, no protective orders, no per-experiment memory namespace, single-operator auth. |
| 3 | Historical research readiness | **NOT READY** | The loader now pages, validates and reports gaps, and the evaluator separates train, validation and held-out windows with no-trade and buy-and-hold baselines. Missing: walk-forward evaluation, multiple-testing control, annualized and benchmark-relative metrics (Sharpe is per bar), and dataset manifests stored with each report. The Binance and Bybit range endpoints are not yet exercised against the live APIs. |
| 4 | Real-model fictional-account research readiness | **BLOCKED (owner)** | No real model has been run (requires a provider key with a spend limit and your authorization). The budget meter is enforced and tested with recorded protocol fixtures, not real billing. |
| 5 | ARM64 deployment readiness | **PARTIAL** | linux/arm64 cross-build and vet pass; the arm64 image builds and serves health and auth under QEMU emulation. Not run on physical ThothOS hardware: performance, storage and thermal behaviour are unknown. |
| 6 | Public-network deployment readiness | **NOT READY** | Single shared bearer token without expiry or rotation API; no TLS termination in the stack; no rate limiting; no multi-user authorization. Keep ATUM on localhost or a trusted LAN. |

## Conditions that must hold before any gate is reconsidered

- An independent reviewer re-runs the evidence (TEST-EVIDENCE.md lists the commands).
- The Go toolchain change (1.25 to 1.26.11) is accepted by the owner, or reverted together with the dependency upgrades it enables (see SECURITY-AUDIT.md).
- No real-money execution path is added. The gateway refuses non-virtual venues and this remains the only order path.

## Recommendation

**GO FOR INDEPENDENT RE-REVIEW** of the remediation branch. This is not a go for merge, release, public deployment or real-model research.
