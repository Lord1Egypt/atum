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
