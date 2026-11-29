# ATUM test evidence

Every entry records the exact revision, command and exit code. "Static" means a code read only. Tests here use offline fixtures, with no external providers or exchanges.

## G0 baseline: 2026-11-28, host: laptop WSL2 (Linux 6.18, amd64), go1.25.0

| Revision | Command | Exit | Result |
|---|---|---|---|
| 77061ea | `go mod verify` | 0 | all modules verified |
| 77061ea | `go vet ./...` | 0 | clean |
| 77061ea | `go build ./cmd/atum` | 0 | |
| 77061ea | `go test ./...` | 0 | 25 packages ok |
| 77061ea | `go test -race ./...` | 1 | `internal/subagent` `TestManager_RegisterAndStart`: DATA RACE in the test mock (`manager_test.go`) |
| G0 branch | `go test -race -count=3 ./internal/subagent/` | 0 | the mock now uses `atomic.Bool` |
| — | web `tsc -b && vite build` | NOT RUN | only `bun.lock` is present; Bun is not installed |
| — | CLI/plugin Bun tests | NOT RUN | Bun is not installed |
| — | Docker build/smoke | NOT RUN | no Dockerfile or Compose file in the repository |

## G1 fixes: 2026-11-28, same host

| Branch | Command | Exit | Result |
|---|---|---|---|
| claude/g1a-execution-boundary (083b022) | `go test -race -count=1 ./...` | 0 | all packages ok |
| claude/g1b-simulator-accounting | `go test -race -count=1 ./...` | 0 | all packages ok |
| claude/g1c-api-auth | `go test -race -count=1 ./...` | 0 | all packages ok |
| claude/g1c-api-auth | real binary `atum serve` + curl | — | health 200; no/bad token 401; valid 200; foreign Origin 403; chat without token 401; `data/auth_token` mode 600; token absent from log |
| claude/g1d-backtest-causality | `go test -race -count=1 ./...` | 0 | all packages ok |
| claude/g1e-persistent-ledger | `go test -race -count=3 ./internal/ledger/` | 0 | ledger suite stable over 3 runs |
| claude/g1e-persistent-ledger | `go test -race -count=1 ./...` | 0 | all packages ok |
| claude/g1e-persistent-ledger | real binary, restart with a changed `virtual.initial_balance` | — | account created with 2500 USDT; after restart with 999999 configured, still 2500 (no silent reset); `/exchanges` lists `paper` with `virtual: true` |
| — | dashboard / TS CLI type-check and build | NOT RUN | Bun not installed |

## G2 Docker and offline workflow: 2026-11-28, Docker 29.9.3, linux/amd64

| Branch | Command | Exit | Result |
|---|---|---|---|
| claude/g2-docker-offline | `go test -race -count=1 ./...` | 0 | all packages ok, including the new static/path-variant, env, synthetic-quote and mock-provider tests |
| claude/g2-docker-offline | `bun install --frozen-lockfile && bun run build` (web, oven/bun 1.3.14 container) | 1 → 0 | at baseline `web/bun.lock` lacked the declared `react-markdown`; the regenerated lockfile only adds entries (0 removed lines); `tsc -b` and the vite build pass, including the G1-c auth.ts changes |
| claude/g2-docker-offline | `bun test` in `cli/` (frozen lockfile) | 0 | 47 pass, 0 fail |
| claude/g2-docker-offline | `bun test` in `plugins/runtime/` (frozen lockfile) | 0 | 158 pass, 0 fail |
| claude/g2-docker-offline | `docker compose config --quiet` | 0 | |
| claude/g2-docker-offline | `docker compose build` | 0 | image about 25 MB, user 65532:65532 |
| claude/g2-docker-offline | `scripts/smoke-offline.sh` | 0 | PASS: healthy; dashboard served; 401 without token; 403 foreign origin; mock agent placed a fictional order through the gateway; position identical after restart; verified backup; token absent from logs |
| claude/g2-docker-offline | online `atum backup` in container, then restore into a fresh server | 0 | restored balance 9899.91122369 USDT and position 0.001539 BTC identical; account not re-created; second backup to the same path refused (exit 1) |
| — | linux/arm64 image build | NOT RUN | not attempted on this host |
| — | GitHub/Gitea CI execution of `.github/workflows/ci.yml` | NOT RUN | workflow added; no Gitea runner configured; not pushed to GitHub |

## G4 provider registry (partial): 2026-11-28

| Branch | Command | Exit | Result |
|---|---|---|---|
| claude/g4-provider-registry | `go test -race -count=1 ./...` | 0 | all packages ok |
| claude/g4-provider-registry | `go test ./internal/provider/` | 0 | resolution and override, OpenRouter refusal, missing key, key file, unsafe URL/header rejection, endpoint join, redirect not followed (no key leak), 8 MiB cap, per-protocol auth headers |
| claude/g4-provider-registry | `go test ./internal/agent/ -run 'Custom|OpenRouter|Gemini'` | 0 | configured chat_completions provider: two-step tool-call round trip against a mock server, custom header, stable session header, usage summed; Gemini key only in a header |
| — | live calls to any external provider | NOT RUN | no credentials or spend authorization |
| — | Responses API, budgets, streaming | NOT IMPLEMENTED | listed in docs/PROVIDER-COMPATIBILITY.md |

## G3 MCP hardening (partial): 2026-11-28

| Branch | Command | Exit | Result |
|---|---|---|---|
| claude/g3-mcp-allowlist | `go test -race -count=1 ./internal/mcp/` | 0 | fixture stdio server (test binary as child process): default deny, allowlist, execution tools blocked even when allowlisted, provider-safe names, untrusted labels, 64 KiB truncation, isError handling, notification skipping, 2 s timeout stops the server, duplicate server refused |
| claude/g3-mcp-allowlist | `go test -race -count=1 ./...` | 0 | all packages ok |
| — | Streamable HTTP transport, real MCP servers | NOT RUN / NOT IMPLEMENTED | |

## G5 experiment runtime (part 1): 2026-11-28

| Branch | Command | Exit | Result |
|---|---|---|---|
| claude/g5-experiment-runtime | `go test -race -count=3 ./internal/experiment/` | 0 | cycles without user messages until max_cycles; pause cancels the in-flight cycle (not counted); resume; stop is final; 3 consecutive failures lead to failed; restart marks running as paused with no auto-resume; validation; capacity limit; shutdown pauses; real mock agent and gateway build a fictional position over 3 cycles |
| claude/g5-experiment-runtime | first run of the above, before the database fix | 1 | `SQLITE_BUSY` on concurrent writes; fixed by DSN pragmas with busy_timeout (G0-24) |
| claude/g5-experiment-runtime | `go test ./internal/database/` | 0 | foreign_keys=1, busy_timeout=5000, journal_mode=wal on 4 pooled connections |
| claude/g5-experiment-runtime | `go test -race -count=2 -run Experiment ./internal/api/` | 0 | REST create (rejects non-virtual venue and unknown fields), start, autonomous cycle event, stop, 409 on restart, 404, 401 without token |
| claude/g5-experiment-runtime | `go test -race -count=1 ./...` | 0 | all packages ok |
| claude/g5-experiment-runtime | `scripts/smoke-offline.sh` | 0 | PASS, now including an autonomous experiment in Docker |
| claude/g4b-experiment-token-budget | `go test -race -count=3 ./internal/experiment/` | 0 | token budget stops new cycles (3 × 400 tokens against a 1000 budget means 3 cycles, then completed); no reported usage pauses the experiment; over-limit spec rejected; old-schema database upgraded in place |
| claude/g4b-experiment-token-budget | `go test -race -count=1 ./...` | 0 | all packages ok |

## Dashboard and concurrency (G5 part 2): 2026-11-28

| Branch | Command | Exit | Result |
|---|---|---|---|
| claude/g5b-dashboard-experiments | `scripts/ui_check.py` in mcr.microsoft.com/playwright/python:v1.48.0-jammy (headless Chromium) against the Compose stack on port 19195 | 1 → 0 | first runs found G0-27 (403 on JS/CSS: blank dashboard), G0-28 (order rejected with SQLITE_BUSY) and G0-29 (P&L formatting); after the fixes: no page errors, token fragment removed, no fabricated figures, experiment created, started and stopped from the Runs tab, cycle shows `place_order (ok)`, Trades shows Long BTC/USDT with -$0.10 P&L (spread plus fee) |
| claude/g5b-dashboard-experiments | `go test -count=1 -run TestFillsSurviveConcurrentWriters ./internal/ledger/` before the fix | 1 | 197 of 200 fills failed with SQLITE_BUSY |
| claude/g5b-dashboard-experiments | same with `_txlock=immediate`, `-race -count=3` | 0 | all fills succeed; ledger reconciles |
| claude/g5b-dashboard-experiments | `bun run build` (web, oven/bun 1.3.14) | 0 | `tsc -b` and vite build pass |
| claude/g5b-dashboard-experiments | `go test -race -count=1 ./...` | 0 | all packages ok |
| claude/g5b-dashboard-experiments | `scripts/smoke-offline.sh` | 0 | PASS |

## Final validation after the security audit: 2026-11-28

| Branch | Command | Exit | Result |
|---|---|---|---|
| claude/g7a-security-audit | `go mod verify`, `go vet ./...`, `go test -race -count=1 ./...` (go1.25.14) | 0 | all packages ok |
| claude/g7a-security-audit | web `bun install --frozen-lockfile && bun run build`, `bun audit` | 0 | built; 0 vulnerabilities (was 23) |
| claude/g7a-security-audit | cli and plugins/runtime `bun test`, `bun audit` | 0 | 47/47 and 158/158 pass; 0 vulnerabilities |
| claude/g7a-security-audit | `docker compose build` (golang 1.25.14 base) | 0 | ~25.5 MB, user 65532 |
| claude/g7a-security-audit | `scripts/smoke-offline.sh` | 0 | PASS (doctor, health, auth, origin, dashboard, scripted order, restart, experiment, accounts/CSV, backup, no token in logs) |
| claude/g7a-security-audit | `scripts/ui_check.py` (headless Chromium) | 0 | PASS, no page errors |
| claude/ci-gitea-runner and later | Gitea Actions runs 16 and 17 (self-hosted runner) | success | go and bun jobs passed; docker job skipped by design |
| — | govulncheck, gosec, image scan | NOT RUN | blocked by session automation policy; see SECURITY-AUDIT.md R-3 |

## PR #4 remediation: 2026-11-28, branch `claude/pr4-remediation`, host: laptop WSL2 (Linux 6.18, amd64), go1.26.11, Docker 29.9.3, bun 1.3.14

Base `e7d9a910` (GitHub PR #4 head and Gitea `main`). "HEAD" below means the commit named in the Revision column; the final branch head is reported in the PR description.

**Data labels.** *Fixture*: recorded or hand-written protocol responses (httptest servers). *Synthetic*: ATUM's deterministic quote generator. *Mock*: the scripted `mock/fixture-agent` provider, which performs no inference. No live market data, real exchange or real model was used.

### Regression tests that fail before their fix (demonstrated)

| Finding | Test | Before (revision) | After |
|---|---|---|---|
| A03 cross-account access | `internal/agent/scope_test.go:TestScopeBlocksCrossAccountAccess`, `TestMockProviderObeysScope` | FAIL on 498f68c: an order filled on acct-b; the mock bought ETH on acct-a | PASS |
| A08 quote mismatch | `internal/ledger/ledger_test.go:TestGatewayFillUsesAuthorizedQuote` | FAIL on ec0ca18^: authorized at 100, filled at 200 | PASS |
| A10 / N01 Gemini idempotency | `internal/agent/idempotency_test.go:TestGeminiOrdersAcrossRunsAreDistinct` | FAIL on ec0ca18: one fill for two runs | PASS |
| A01 overshoot | `TestTokenBudgetStopsNewCycles` (old) accepted 1,200 tokens against 1,000 | removed | replaced by `TestTokenBudgetNeverOvershoots` (used 1,600 of 2,000; the request that would not fit was never sent) |

The other new tests (budgets, missing usage, lifecycle, persistence failures, daily loss, stop-loss, historical data, MCP, provenance, WebSocket tickets) exercise behaviour that did not exist before, so a before/after failure was not separately demonstrated for each.

### Commands

| Revision | Command | Exit | Result |
|---|---|---|---|
| 0ab9ce5 | `go mod verify` | 0 | all modules verified |
| 0ab9ce5 | `go vet ./...`; `GOOS=linux GOARCH=arm64 go vet ./...` | 0 | clean |
| 0ab9ce5 | `go test -race -count=1 -json ./...` | 0 | 645 tests and subtests pass, 1 skip (MCP fixture helper process), 33 packages; 45 s |
| 0ab9ce5 | `go test -count=1 -coverprofile ./...` | 0 | 59.9 % statement coverage (see PERFORMANCE-REPORT.md for per-package figures) |
| 0ab9ce5 | `go test -race -count=3 -run 'Rapid\|Overlap' ./internal/experiment/` | 0 | lifecycle concurrency tests stable over 3 runs |
| 3217c93 | `CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build -trimpath ./cmd/atum` | 0 | ELF aarch64, static, 18,363,743 bytes, sha256 `bb7dde2f701f1c4fbfdde9240f09166fa2c4d049b5f965eed691084edce47c36` |
| 3217c93 | `docker buildx build --platform linux/arm64 --load -t atum:arm64 .` then `docker run --platform linux/arm64` (QEMU) | 0 | `atum version`: Atum 0.1.0; `serve`: health 200, no token 401, token 200 |
| 80c2040 | web `bun install --frozen-lockfile && bun run build` (oven/bun:1.3.14) | 0 | `tsc -b` and vite build pass; bundle contains no tradingview, googleapis, localStorage token write or access_token |
| 80c2040 | cli `bun test`; plugins/runtime `bun test`; `bun audit` in both | 0 | 47/47 and 158/158 pass; 0 vulnerabilities |
| 6f19e27 | `scripts/smoke-offline.sh` | 0 | PASS: doctor, health, auth, origin, dashboard, scripted fictional order, restart persistence, autonomous experiment, accounts and CSV export, backup, no token in logs |
| 80c2040 | `scripts/ui_check.py` (mcr.microsoft.com/playwright/python:v1.48.0-jammy, headless Chromium) against the Compose stack | 0 | PASS: no page errors; CSP header strict; token not in localStorage; no third-party requests; no TradingView widget; synthetic quotes labeled SYNTHETIC; experiment created, started, stopped; fictional long position shown |
| 0ab9ce5 | govulncheck v1.10.0 (in golang 1.26.11 image) | 0 | No vulnerabilities found |
| 0ab9ce5 | staticcheck v0.8.2 | 0 | clean |
| 0ab9ce5 | gosec v2.30.0 | 1 (findings) | 129 findings, triaged in SECURITY-AUDIT.md §6.3 |
| c49cea5 | gitleaks v8.28.0 `dir` | 0 | no leaks found (60-commit history scan: 6 findings, 5 third-party credentials now redacted in the tree, 1 test constant) |
| 6f19e27 | Trivy 0.67.2 `fs` (vuln, misconfig) and `image atum:local` | 0 | 0 findings |
| 6f19e27 | hadolint v2.14.0; `docker compose config -q` | 0 | clean |
| 6f19e27 | Trivy CycloneDX SBOM of `atum:local` | 0 | 24 components |
| 3217c93 | Gitea Actions run 25 (PR #28) | see PR | recorded in the PR description |

### Not run

| Check | Reason |
|---|---|
| Real model, live market data, cTrader | No credentials or authorization (owner decision) |
| Physical ARM64 (ThothOS) | No device access in this session; emulation only |
| Soak test (hours, ten experiments, outages) | Not run; RD-002 G7 |
| Property or fuzz tests for the ledger | Not added in this remediation |
| GitHub-hosted CI on the new workflow | Runs when the branch is pushed to `research-alpha` (PR #4) |

## Second remediation round (R01–R07): 2026-11-28, branch `claude/pr4-remediation`, go1.26.11, Docker 29.9.3, bun 1.3.14

Reviewed head `d3a1d69`. Same data labels as the previous section; no live market data, real exchange or real model was used.

### CI reconciliation (correction)

GitHub run 46196680350 at `d3a1d69` had **5 GitHub Actions jobs** (go, go-security, arm64-build, bun, docker), all successful. The sixth check shown on the PR was **GitGuardian Security Checks**, an external app outside the workflow. The earlier description "six successful GitHub CI jobs" was wrong; the correct statement is 5 jobs plus 1 external check. Gitea run 25 for the same branch was **cancelled** by a newer push (concurrency group), and run 26 then ran on the docs commit.

### Regressions demonstrated against the reviewed head

| Finding | Test | On `d3a1d69` | Now |
|---|---|---|---|
| R02 | `internal/agent/riskcheck_test.go:TestRiskCheckMatchesExecution` | FAIL: `risk_check` returned `"allowed":true` for an order execution rejected (9 % daily loss) | PASS |
| N18 | `internal/research/science_test.go:TestLookAheadDetectedAndBlocked` | FAIL with the old `candles[:i+1]`: the cheating strategy traded on a future bar | PASS |
| N17 | `TestAnnualization` | FAIL during development: t ≈ 4×10¹³ from floating-point noise | PASS |

### Commands

| Revision | Command | Exit | Result |
|---|---|---|---|
| 90b8acf | `go mod verify`; `go vet ./...` | 0 | all modules verified; clean |
| 90b8acf | `go test -race -count=1 ./...` | 0 | 670 tests and subtests pass, 1 skip (MCP fixture helper process), 34 packages |
| 5a20b43 | `go test -count=1 -coverprofile ./...` | 0 | 61.0 % statements (was 59.9 %) |
| b500600 | `go test -race -count=5` (experiment, execution, ledger, budget, mcp) | 0 | stable |
| b500600 | `go test -race -count=10 -run 'Rapid\|Overlap\|Concurrent\|StaleRun\|NoDoubleCharge\|AuthorizeRun'` | 0 | stable |
| 5a20b43 | cli `bun test`; plugins/runtime `bun test`; web `bun run build`; `bun audit` in all three | 0 | 47/47, 158/158, build OK, 0 vulnerabilities |
| 5a20b43 | `scripts/smoke-offline.sh` | 0 | PASS |
| 5a20b43 | `scripts/ui_check.py` (headless Chromium) against the Compose stack | 0 | PASS, no page errors |
| 856cfde (image) | `SOAK_SECONDS=2700 scripts/soak-offline.sh` (45 minutes, 4 experiments requested, 2 started and 2 refused at `max_running`) | 0 | 89 samples; ledger reconciled at every sample; restart at 22.5 minutes: both running experiments paused ("resume explicitly"), no outstanding reservations, resumed with new generations; 950 cycles; backup restored into a fresh stack with identical accounts; no panic, data race or persistence failure in the log. RSS 14.6 to 19.8 MiB (warm-up to about 19 MiB, then a slow creep of a few hundred KiB over 15 minutes, unresolved in this duration); CPU mean 0.25 %, max 6.1 % |
| b500600 | `docker build` (amd64) | 0 | 26.6 MB, user 65532 |
| b500600 | `docker buildx build --platform linux/arm64` then `docker run --platform linux/arm64` (QEMU emulation) | 0 | health 200; no token 401; token 200; accounts 200; `atum version` Atum 0.1.0. **Not physical hardware** |
| 856cfde | govulncheck v1.10.0; staticcheck v0.8.2 | 0 | no vulnerabilities; clean |
| 856cfde | gosec v2.30.0 | 1 (findings) | 130; the new G104 was fixed in b500600 |
| b500600 | gitleaks v8.28.0 `dir` | 0 | no leaks found |
| b500600 | gitleaks v8.28.0 `git` | 1 (findings) | 6 historical findings: 5 third-party (R07, open) and 1 dummy test token |
| b500600 | Trivy 0.67.2 `fs` (vuln, misconfig) and `image atum:validate` | 0 | 0 findings |
| b500600 | hadolint v2.14.0; `docker compose config -q` | 0 | clean |
| b500600 | Trivy CycloneDX SBOM of `atum:validate` | 0 | 25 components; file sha256 `cdfa8380e9f41ba7ada7d10fbe41e89ff3f6d5671b1b03774f995c2f37f14dd2` |
| 1fd7600 | upstream byte comparison of all 4,405 strategy-library manifest entries (raw.githubusercontent.com at recorded commits) | 0 | 4,403 identical, 2 differ (this audit's redactions), 0 unreachable |
| 83f57e9 | `atum evaluate --csv` on a seeded synthetic random walk (2,000 hourly bars; synthetic, not market data) | 0 | report produced; no strategy selected (correct for noise); walk-forward and manifest present |

### Not run

| Check | Reason |
|---|---|
| Real model, live market data, cTrader, real MCP servers | No credentials or authorization |
| Physical ARM64 (ThothOS) | No device access; QEMU emulation only |
| Soak longer than 45 minutes | Not run; the memory creep needs a multi-hour run to resolve |
| Ledger property or fuzz tests | Not added |
