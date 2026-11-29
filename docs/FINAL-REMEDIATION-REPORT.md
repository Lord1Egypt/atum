# ATUM final remediation report (second review round)

**Date:** 2026-11-28 · **Reviewed head:** `d3a1d69a3a2da1d14a8a0fe5e78826800a78e0eb` (GitHub PR #4) · **Last code commit of this round:** `90b8acf`. The documentation commits that follow, and the exact final HEAD, are recorded in the PR description. · **Author:** Claude Code (developer). This is not independent approval.

## 1. Owner decisions applied

| Decision | How it was applied |
|---|---|
| Go 1.26.11 approved, pinned and reproducible | go.mod `toolchain go1.26.11`; Dockerfile base pinned by digest; CI uses `go-version-file: go.mod` |
| Preserve architecture and the Gitea-first workflow | No component replaced. The branch was pushed to Gitea first, then to GitHub `research-alpha` (no force push) |
| No history rewrite | None performed. A plan is ready (SECURITY-AUDIT.md §7.3) |
| Quarantine unverified strategy files | All 4,405 files verified against upstream; 4 files quarantined (`strategy-library/INTEGRITY.json`) |
| Defer PineTS | Not touched |
| No real money, paid inference, live integrations; no merge, tag, release or deploy | Respected; all testing offline |

## 2. Mandatory corrections

| ID | Severity | Root cause | Correction | Regression tests | Commit | Evidence | Residual risk |
|---|---|---|---|---|---|---|---|
| R01 | P1 | Unknown tool names were treated as read-only in experiments and forwarded to MCP | Capability classes for every built-in tool. External tools only by exact registration, with per-tool approval for experiments. Everything else denied and never forwarded. Experiments are offered only permitted tools | `TestEveryDefinedToolIsClassified`, `TestUnclassifiedAndExternalToolsFailClosed` | 4c81212 | race suite | none known |
| R02 | P1 | `risk_check` had its own state (no daily PnL) | `Gateway.evaluate` is the only evaluation (Preview and Place). Added aggregate symbol exposure and fee-inclusive cash checks. Retries replay before evaluation. Preview labeled preliminary | `TestRiskCheckMatchesExecution` (fails on d3a1d69), `TestPreviewAndPlaceAgree`, `TestFeeCountedAgainstCash`, `TestPreviewRejectsNonFiniteAndUnsupported`, `TestGatewayIdempotentRetryAndConflict` | fad4d8b | race suite | A preview can be overtaken by price and state changes before execution |
| R03 | P1 | Dashboard chat was unmetered | Global durable daily budget (tokens, optional USD at each provider's prices) combined with experiment and sub-agent budgets. No meter means refusal; serve refuses to start without the global meter | `TestNoUnmeteredProviderPath`, `TestGlobalMeterChargesChatAndExperiments`, `TestCancelledRequestChargedInFull`, `internal/budget/budget_test.go` (concurrency, USD cap, combined rollback, recovery, usage above bound) | 982ce2b, b500600 | race suite, 10 repetitions | Application-enforced from request bounds and reported usage; only a provider-side spend limit is an external guarantee. The TypeScript plugin runtime's LLM clients are unmetered but not launched by ATUM |
| R04 | P1 | Fencing covered database writes but not order placement | Every experiment order re-checks the run generation and status. Settlement refuses unheld reservations. Order retries replay the original fill after restart; conflicting reuse is rejected | `TestStaleRunCannotTrade`, `TestAuthorizeRunFencesOrders`, `TestNoDoubleChargeOrNegativeReservation`, `TestRapidLifecycleTransitions`; soak restart check | 4c81212, fad4d8b | race suite, soak | No delete endpoint exists, so there is no deletion race |
| R05 | P1 | Read-only behaviour of external servers cannot be proven | `attest_read_only` gate plus allowlist; per-call audit records (sizes, duration, outcome, no content); experiment approval; minimal environment, deadlines, size and concurrency limits | `TestMCPServerRequiresAttestationAndAllowlist`, `TestExternalCallsAudited`, earlier MCP tests | bbe5ecf | race suite | **PARTIAL:** rests on the operator's attestation |
| R06 | P2 | The importer hashed normalized content | Upstream byte comparison of all 4,405 entries: 4,403 identical. 244 mismatches explained (235 line endings, 9 unidentified normalization; files identical to upstream). Manifest unchanged. 4 files quarantined. Guard test: no code references the library, and it stays out of the Docker context | `TestStrategyLibraryIsNeverExecuted` | 1fd7600 | INTEGRITY.json | — |
| R07 | P1 (third parties) | Upstream authors committed credentials that the import copied | Tree clean. Affected commits documented without values. Revocation and cleanup plan written. Credentials never tested or used | gitleaks `dir` and `git` | c49cea5 (earlier) | gitleaks | **OPEN:** needs owner authorization (notify authors; optional history rewrite) |

**Found during this round and fixed:**

- **N16:** a per-bar Sharpe ratio was used for comparison, with no multiple-testing control and no walk-forward.
- **N17:** floating-point noise produced absurd significance.
- **N18:** strategies could read future bars through slice capacity. Demonstrated, and fixed in the engine.
- **N19:** retries were re-evaluated against their own fill.
- **N20:** the CI job count was misreported (5 Actions jobs plus 1 external check, not 6 jobs).

Full register: [AUDIT-FINDINGS.json](AUDIT-FINDINGS.json), 40 findings.

| Status | Count | Findings |
|---|---|---|
| Fixed | 36 | — |
| Partial | 2 | A11, R05 (external MCP read-only rests on attestation) |
| Open | 2 | N12, R07 (the same history exposure) |

## 3. Historical research readiness

The infrastructure is complete for offline use. Details in [HISTORICAL-RESEARCH-VALIDATION.md](HISTORICAL-RESEARCH-VALIDATION.md).
- Anchored and rolling walk-forward.
- Untouched held-out window.
- Holm-Bonferroni selection.
- Annualized and benchmark-relative metrics.
- Cost sensitivity.
- Causality checks.
- Dataset manifests.
- Deterministic reports.

Not ready for real historical research until an approved dataset exists. Serial-correlation-robust tests and regime analysis are next on the roadmap.

## 4. Capability gap analysis

[RESEARCH-CAPABILITY-MATRIX.md](RESEARCH-CAPABILITY-MATRIX.md) covers 15 capabilities:

| Classification | Count |
|---|---|
| Implemented and verified (offline) | 5 |
| Implemented but unverified | 2 |
| Partial | 4 |
| Not implemented | 2 |
| Blocked by owner | 2 |

The ordered plan is in [RESEARCH-READINESS-ROADMAP.md](RESEARCH-READINESS-ROADMAP.md).

## 5. Validation

Details in TEST-EVIDENCE.md.

| Check | Result |
|---|---|
| Go suite | `go mod verify`, vet and the race suite pass: 670 tests, 34 packages, 61.0 % coverage |
| Repeated concurrency runs | 5x and 10x, stable |
| CLI and plugin runtime | 47/47 and 158/158 |
| Dashboard | builds |
| `bun audit` | 0 in all three packages |
| Headless browser | PASS |
| Docker offline smoke | PASS |
| 45-minute soak (restart semantics, reconciliation, backup and exact restore) | PASS |
| Images | amd64 and arm64 build |
| ARM64 emulation smoke | PASS |
| Scanners | govulncheck, staticcheck, gitleaks `dir`, Trivy `fs` and image, hadolint: clean. gosec triaged |
| SBOM | regenerated, 25 components |

**Not run:**
- Physical ARM64 hardware.
- Real models and live data.
- A soak test longer than 45 minutes (memory creep unresolved).
- Ledger fuzz tests.

## 6. Coverage disclosure

Manual review and automated scanning are separate.
- [REPOSITORY-COVERAGE.json](REPOSITORY-COVERAGE.json) classifies every tracked file at the final documentation commit.
- Files read in full are listed separately from files reviewed in changed regions and from files covered only by tools.
- The strategy library was verified byte for byte against upstream, but was not reviewed manually.

## 7. Verdict

**GO FOR INDEPENDENT RE-REVIEW.**
- All mandatory corrections are implemented with regression tests, except R07, which by mandate waits for your authorization. R05 is bounded by what can be proven without credentials.
- Offline validation is complete.
- The remaining blockers are owner decisions or hardware: credentials, authorization to spend, a history rewrite, PineTS licensing and ThothOS access.

This is not a recommendation to merge, release, deploy or start real-model research.
