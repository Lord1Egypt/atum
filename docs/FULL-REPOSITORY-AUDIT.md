# ATUM full repository audit and remediation

**Date:** 2026-11-28 · **Auditor:** Claude Code (developer of the remediation; this is not independent approval) · **Reviewed base:** `e7d9a910f4ca9bd7b30aebcffe80de566ac2e130` (GitHub PR #4 head, Gitea `main`) · **Original baseline:** `77061eab9a27ce92ddee70e523ae40c69356ba05` (GitHub `main`) · **Branch:** `claude/pr4-remediation`; the final HEAD is recorded in the PR description.

## 1. Scope

- **The full tracked tree: 4,766 files** at the documentation commit `d247674`.
  - 4,413 are the imported strategy library (inventoried and statically scanned, never executed).
  - 353 are first-party code, configuration and documentation.
- **The 13 findings of the independent review of PR #4 (A01 to A13).** Each was re-verified against the code at the reviewed base.
- **New defects** found during the audit.
- **Security:** dependency, secret, container and configuration scanning with pinned tools.
- **Runtime validation:** dashboard, CLI, plugin runtime, Docker offline smoke and a headless browser.
- **Scientific validity** of the evaluation harness, and an inventory of the strategy library.

Out of scope, by mandate:
- real-money execution;
- paid or live integrations;
- deployment, merge, tagging or release;
- executing third-party strategy code.

## 2. Method

1. **Read the governing documents.**
   - `AGENTS.md`, `SECURITY.md` and RD-002 v1.5.
   - The existing audit, deployment and test-evidence documents.
2. **Verify each reported finding against the code** before changing anything. Where practical, write a regression test that fails on the old revision; four are demonstrated in TEST-EVIDENCE.md.
3. **Make the smallest architectural fix** that removes the root cause, then run the affected package and the full race suite.
4. **Run the pinned scanners and triage every finding by hand.** Fix the material ones; document the rest with reasons.
5. **Exercise the product end to end.**
   - Docker offline smoke.
   - Headless Chromium against the Compose stack.
   - CLI and plugin suites.
   - An emulated ARM64 run.

Coverage is recorded per file in [REPOSITORY-COVERAGE.json](REPOSITORY-COVERAGE.json).

| Classification | Files | Meaning |
|---|---|---|
| manually-reviewed-full | 35 | read in full during this audit |
| manually-reviewed-changed-regions | 48 | changed here; the changed regions and their callers were reviewed, not every line |
| automatically-analyzed | 206 | covered by vet, staticcheck, gosec, govulncheck, the race suite, tsc, Bun tests or Trivy; not read line by line |
| requirements-read | 8 | RD-002 revisions, AGENTS.md, SECURITY.md |
| documentation-or-data | 52 | read where relevant |
| generated-or-lockfile | 4 | integrity checked by the package manager |
| imported-third-party | 4,413 | strategy library: inventory, licence, hash integrity, duplicate and static pattern checks |

The counts come from the manifest generated at this branch. **No claim of complete manual review is made.** Only 35 files were read in full in this audit. Earlier passes (REPOSITORY-AUDIT.md) covered other files and are not re-counted here.

## 3. Severity definitions

- **P0:** a real-money path, credential exposure, or corrupted accounting in normal use.
- **P1:** breaks a safety, accounting, authorization or research-validity guarantee.
- **P2:** wrong or misleading behaviour with limited impact.
- **P3:** hardening.

## 4. Findings

28 findings are recorded in [AUDIT-FINDINGS.json](AUDIT-FINDINGS.json): 13 reported by the review and 15 new.

| ID | Sev | Finding | Status | Commit |
|---|---|---|---|---|
| A01 | P1 | Budgets checked only between cycles; the previous cycle's cost was used as the reservation | FIXED: durable per-request reservation | 498f68c, 3d56b7f, dd8234c |
| A02 | P1 | Missing usage decoded as zero | FIXED: four protocols | 498f68c |
| A03 | P1 | Experiment limits only in the prompt | FIXED: tool-layer scope; limits in §7 | fdf4b8d, 669a114 |
| A04 | P1 | Overlapping workers after pause and resume | FIXED: generations, fencing, join | 3d56b7f, 0ab9ce5 |
| A05 | P1 | Ignored database errors | FIXED on accounting paths; low-severity remainder documented | 3d56b7f, 4322e6d |
| A06 | P1 | Daily loss never populated | FIXED (UTC day, spot) | ec0ca18 |
| A07 | P1 | Stop-loss assumed to protect | FIXED by refusing unenforced stops | ec0ca18 |
| A08 | P1 | Risk check and fill on different quotes | FIXED: single validated snapshot | ec0ca18 |
| A09 | P1 | Historical loader never paged into the past | FIXED | 99db847 |
| A10 | P1 | Mock ignored scope; colliding idempotency keys | FIXED | fdf4b8d, bbd03d3 |
| A11 | P1 | MCP safety based on names only | PARTIAL: hardened; read-only cannot be proven by names | 33e90ca |
| A12 | P1 | Third-party script beside the token | FIXED | a83245f |
| A13 | P2 | No data provenance | FIXED | 8fcc06a, 80c2040 |
| N01 | P1 | Gemini orders replayed the first fill | FIXED | bbd03d3 |
| N02 | P1 | Sub-agent inference unmetered | FIXED | dd8234c |
| N03 | P1 | MCP servers inherited all secrets | FIXED | 33e90ca |
| N04 | P1 | Unsupported Go toolchain; vulnerable modules (one reachable) | FIXED (owner may veto) | f79e274, 6f19e27 |
| N05 | P2 | Stale runtime base image | FIXED | 6f19e27 |
| N06 | P2 | No `ReadHeaderTimeout` | FIXED | 4322e6d |
| N07 | P3 | Log injection through the request path | FIXED | 4322e6d |
| N08 | P2 | Malformed tool arguments executed with empty input | FIXED | 4322e6d |
| N09 | P2 | Binance parse errors became zero prices | FIXED | 4322e6d |
| N10 | P2 | Audit chain restarted silently | FIXED | 4322e6d |
| N11 | P2 | Fabricated dashboard data; synthetic quotes labeled LIVE | FIXED | a83245f, 80c2040 |
| N12 | P1 (third parties) | Credentials in imported strategies | PARTIAL: redacted in the tree; remain in history | c49cea5 |
| N13 | P2 | 244 library files differ from their recorded sha256 | OPEN | — |
| N14 | P3 | WebSocket reconnect after unmount | FIXED | a83245f |
| N15 | P3 | Dead code and deprecated API | FIXED | 4322e6d, 3217c93 |

**By severity:**
- 17 P1: 15 fixed, A11 and N12 partial.
- 8 P2: 7 fixed, N13 open.
- 3 P3: all fixed.

No P0 was found in this pass.

### Root causes, in short

- **Safety in prompts and conventions instead of code** (A03, A07, A10).
  - **Fix:** enforcement moved into the tool layer and the execution gateway.
- **Checks made once per cycle instead of per request** (A01, A02, N02).
  - **Fix:** a reservation-based meter at the single provider-call choke point (`agent.providerCall`, `LLMCaller.post`).
- **Lifecycle state in memory without an owner token** (A04).
  - **Fix:** persisted generations and fencing on every write.
- **Two code paths for one fact** (A08: two quotes; A09: "latest" used as "range").
  - **Fix:** one snapshot and an explicit range interface.
- **Silent defaults on errors** (A02, A05, N08, N09, N10).
  - **Fix:** unknown is kept distinct from zero, and errors stop the action.

## 5. Security audit

Summarized from SECURITY-AUDIT.md §6.
- govulncheck, staticcheck, gitleaks (working tree), Trivy (filesystem and image) and hadolint are **clean**.
- gosec's 129 remaining findings are triaged and none is material.
- A CycloneDX SBOM is generated.
- All tools are version-pinned, and CI runs them (`go-security`, `arm64-build` and the GitHub-only `docker` job).

Residual risks:
- A single operator token without expiry.
- External MCP tools cannot be proven read-only.
- Third-party secrets remain in git history.
- `gorilla/websocket` is pinned to an untagged fix commit.
- The Gitea runner holds the host Docker socket (R-1).

## 6. Strategy library

| Property | Evidence |
|---|---|
| Files and repositories | 4,407 strategy files from 433 repositories, 511 directories; 64 MB |
| Languages | Pine 3,092 (2,336 indicators, 757 strategies), Python 652, MQL5 472, MQL4 189 |
| Pine versions | v6 1,445; v5 1,128; v4 385; v3 102; v2 2; v7 1; none 29 |
| Licences (from the manifest) | MIT 3,055; MPL-2.0 1,167; Apache-2.0 155; BSD-3 17; Unlicense 8; CC0 3. No GPL or AGPL in the manifest. MPL-2.0 requires that modified files stay MPL. ATTRIBUTIONS.md records sources |
| Duplicates | 0 exact; 44 near-duplicates (identical after removing comments and whitespace) |
| Provenance integrity | 246 files differ from the manifest sha256: 2 are this audit's redactions, 244 are unexplained (same size, different content); 2 files are not in the manifest (`backtest/*.py`) |
| Look-ahead risk (static) | 81 Pine files use `lookahead=barmerge.lookahead_on`; 225 call `security()` without an explicit lookahead argument. Both need a per-file check before any use |
| Risky code (static) | Python: subprocess 30, requests 27, socket 20, ccxt 18, eval 7, pickle 5, exec 3, os.system 1. MQL: WebRequest 32, DLL `#import` 9, live order calls (OrderSend or CTrade) in 358+ files |
| Secrets | 5 third-party credentials found and redacted (N12) |
| Runtime compatibility | **0 files are executable by ATUM.** The backtester runs four built-in rule strategies; there is no Pine, MQL or Python runtime. Collected is not supported |

The library must be treated as untrusted reference material. Executing any of it needs an isolated sandbox and your authorization.

## 7. Scientific validity of the evaluation harness

| Property | Assessment |
|---|---|
| Causality | Next-bar-open fills (earlier pass, G0); only closed bars are loaded now (A09) |
| Chronology and windows | train, validation and held-out windows in order (60/20/20); each window starts flat with fresh capital; built-in strategies are stateless, so no state leaks between windows |
| Selection | best validation return, which must beat no-trade; held-out results of other strategies are shown but not used for selection |
| Baselines | no-trade and buy-and-hold are always included |
| Costs | one shared cost model (fees and slippage) |
| Dataset identity | the loader computes a dataset SHA-256 (A09); reports do not yet store a dataset manifest |
| Sharpe ratio | **per-bar mean over standard deviation: not annualized, no risk-free rate.** Values are not comparable across timeframes. To be fixed before historical research |
| Multiple testing | not controlled; selecting the best of N on validation inflates its expected performance |
| Walk-forward | not implemented |
| Negative results | retained (all windows and strategies are reported) |

The highest historical return is never presented as evidence of future profitability. Synthetic integration tests, historical evaluation and real-model forward paper research remain separate activities (RELEASE-READINESS.md gates 2, 3 and 4).

## 8. Remaining risks and unverified hypotheses

- **Budget accuracy.** The bound assumes at most one input token per request byte plus 256, and that providers honour `max_tokens`. Hidden billed categories not reported in usage cannot be seen. This was tested only with protocol fixtures, not real billing.
- **Spot only.** Daily PnL assumes the account's quote asset; there is no FX conversion. Short, margin, leverage, futures, CFDs and stop or limit orders are unsupported and are refused or labeled.
- **Experiment isolation.** Isolation covers accounts, symbols, prompts and memory exclusion. It does not cover per-experiment memory namespaces, per-experiment event streams or per-experiment models.
- **Remaining unchecked errors.** About 95 gosec G104 findings remain; they were reviewed as non-material but not all fixed.
- **No soak test, no physical ARM64 test, no live endpoint test.**

## 9. Blockers (owner)

1. Go toolchain change: accept or veto.
2. Git history rewrite for third-party secrets.
3. Credentials: cTrader read-only, a model provider with a spend limit, MCP tool approvals.
4. PineTS AGPL licence decision.
5. ThothOS device access.

## 10. Independent re-review instructions

Run on a clean checkout of the branch head:

```bash
git rev-parse HEAD
go version                          # go1.26.11 via the go.mod toolchain line
go mod verify && go vet ./...
go test -race -count=1 ./...        # expect 33 packages ok
go test -race -count=1 -run 'Scope|Budget|Usage|Gemini|Malformed' ./internal/agent/
go test -race -count=3 ./internal/experiment/ ./internal/execution/ ./internal/ledger/ ./internal/backtest/ ./internal/mcp/
(cd web && bun install --frozen-lockfile && bun run build)
(cd cli && bun install --frozen-lockfile && bun test)
(cd plugins/runtime && bun install --frozen-lockfile && bun test)
scripts/smoke-offline.sh
# Scanners: see .github/workflows/ci.yml (go-security and docker jobs) for the pinned commands
```

**To see a regression fail, check out the test on the earlier revision named in TEST-EVIDENCE.md.**
- Scope tests: on `498f68c` they need a small shim, because `Scope` did not exist yet.
- A08: `TestGatewayFillUsesAuthorizedQuote` on `669a114`.
- Gemini keys: `TestGeminiOrdersAcrossRunsAreDistinct` on `ec0ca18`.

**What to scrutinize:**
- `internal/experiment/meter.go` and `experiment.go`: the reservation SQL, fencing and recovery.
- `internal/agent/scope.go`: the tool classification. A newly added tool that is not classified is treated as read-only.
- `internal/execution/gateway.go`: `validQuote` and `dailyPnL`.
- `internal/backtest/data.go`: gap and window logic.
- `internal/api/wsticket.go`.
- The Go toolchain change.

## 11. Recommendation

**GO FOR INDEPENDENT RE-REVIEW.** The reported P1 findings are fixed or explicitly bounded (A11, N12). The regressions and the full suites pass, and the scanners are clean. This is not a recommendation to merge, release, deploy or start real-model research. Those remain blocked on independent review and on the owner decisions in §9.
