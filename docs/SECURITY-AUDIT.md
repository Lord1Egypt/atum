# ATUM security audit (RD-002 G7A)

**Date:** 2026-11-28 · **Auditor:** Claude Code (developer role; independent Codex review still required per AGENTS.md) · **Scope:** the full stacked change set on Gitea (#1 to #27) plus the untouched legacy code it depends on.

This is an evidence-based assessment, not a guarantee. No "cannot be hacked" claim is made. Severity follows AGENTS.md (P0 to P3).

## 1. Method

| Check | Tool / method | Result |
|---|---|---|
| Secret scan, all 46 commits plus the 4,405-file strategy library | `git grep` over every revision for OpenAI/Anthropic, GitHub, AWS, Slack and Telegram token patterns, private-key blocks, and hardcoded `api_key/secret/password = "…"` literals | PASS: nothing found |
| JS dependencies (dashboard, CLI, plugin runtime) | `bun audit` (bun 1.3.14) | dashboard 23 advisories (11 high), all build-time, fixed to 0; CLI and plugin runtime 0 |
| Go dependencies | manual version review of `go.mod`; toolchain patch level | stdlib 14 patch releases behind, fixed (S-01); module versions current |
| `govulncheck`, `gosec`, container image scan | — | **NOT RUN**: fetching these third-party tools was blocked by this session's automation policy. Recommendation in §5. |
| Static analysis | `go vet ./...` | PASS |
| Manual review | auth, origin/CORS, WebSocket, static serving, execution gateway, ledger, experiments, provider HTTP, MCP stdio and HTTP, vault, config files, exchange adapters, Telegram bot, plugin IPC, CLI, npm scripts, Docker/Compose, CI | findings below |
| Regression tests | `go test -race ./...`, Bun suites, Docker smoke, headless-browser check | PASS (see TEST-EVIDENCE.md) |

## 2. Findings fixed in this audit pass

| ID | Sev | Finding | Fix | Evidence |
|---|---|---|---|---|
| S-01 | P2 | Go toolchain pinned to 1.25.0. The image and builds lacked 14 patch releases of standard-library security fixes. | `toolchain go1.25.14` in go.mod; Dockerfile pinned to `golang:1.25.14-bookworm@sha256:3b4a1151…` | `go version` gives go1.25.14; full suite passes |
| S-02 | P2 | Dashboard build chain had 23 known advisories (11 high: picomatch ReDoS, browserslist OOM, vite/postcss and others). They affect the build machine and the Vite dev server, not the shipped bundle. | In-range `bun update` plus `overrides` for patched transitive versions | `bun audit`: 0; `tsc -b` and vite build pass |
| S-03 | P2 | `config.Save` wrote the YAML at mode 0644; the setup wizard falls back to storing exchange credentials there. | Written and re-chmodded to 0600 | `TestSaveIsPrivate` |
| S-04 | P2 | WebSocket: no read limit, no deadlines, unlimited subscriptions of any length (an authenticated client could exhaust memory, and dead peers were never detected). | 8 KiB read limit, 60 s pong deadline with pings, write deadlines, at most 64 subscriptions of at most 128 characters | `TestWebSocketLimits` |
| S-05 | P2 | Binance and Bybit REST used `http.DefaultClient` (no timeout, follows redirects with signed requests) and unbounded `io.ReadAll`. | 30 s timeout, redirects refused, 16 MiB body cap | build plus adapter tests |
| S-06 | P3 | Vault PBKDF2-SHA256 at 100k iterations (OWASP currently recommends 600k), with no version field. | Iteration count stored; new vaults use 600k; legacy vaults open and are re-keyed with a fresh salt on the next save | `TestVaultLegacyUpgrade` |
| S-07 | P3 | Data directory created with mode 0755. | 0700 (the token file was already 0600) | code |
| S-08 | P3 | CLI webhook test `http.Post` had no timeout. | 15 s timeout, 1 MiB response drain | code |
| S-09 | P3 | Model-controlled `backtest` tool accepted any `days` or `capital` (unbounded history fetch). | `days` 1–3650, `capital` up to 1e12, like the HTTP API | `TestBacktestToolBounds` |
| S-10 | P3 | No anti-framing headers (clickjacking of the dashboard). | `X-Frame-Options: DENY`, `CSP frame-ancestors 'none'`, `nosniff`, `no-referrer` on every response | `TestSecurityHeaders` |
| S-11 | P3 (functional) | The npm `atum chat` REPL sent the wrong request shape and no token; a TS CLI call lacked the token. | Correct `messages` payload, history, `ATUM_AUTH_TOKEN` header | `node --check`; CLI tests |

## 3. Findings fixed earlier in this change set (summary)

P0: real-money order path reachable from chat (G0-01); fail-open risk (G0-02); fabricated balances (G0-03); simulator minted money (G0-04); fake MCP fills (G0-08); unauthenticated API with `*` CORS (G0-09); every external MCP tool exposed, including order tools (G0-23); fictional orders failing with SQLITE_BUSY (G0-28).
P1/P2: JSON injection in errors and unbounded chat (G0-25); Gemini key in URL (G0-13); provider redirects and unbounded bodies (G0-12); blank dashboard from the origin filter (G0-27); `/backtest` nil-database panic (G0-30); silent strategy substitution (G0-30); fabricated UI data (G0-26).
Details: REPOSITORY-AUDIT.md.

## 4. Verified boundaries (checked and holding)

- **No real-money execution path.** Only `VirtualVenue` adapters accept orders (tested with a counting fake exchange), and a cancelled context cannot place a late order. MCP execution tools are never exposed, and the inbound MCP server and GraphQL return "unsupported".
- **Authentication.** A 256-bit bearer token compared in constant time, generated 0600 or read from env or a secret file. It fails closed when unconfigured, is never logged (the query string is dropped from logs), and protects `/api/*` and `/ws`. DNS rebinding passes the same-origin check but still has no token.
- **Static serving.** Dotfiles and traversal are blocked (tested, including encoded paths), and odd API path spellings never reach an unprotected handler.
- **Ledger integrity.** Fixed-point amounts, rounding never in the account's favor, idempotent fills, startup and API reconciliation, tamper detection.
- **Untrusted input.** Tool output and MCP data are labeled as untrusted. Persona prompts tell the agent to treat them as data. Request bodies have size limits and unknown fields are rejected on the new endpoints. CSV export is formula-safe and CSV import is strictly validated.
- **Telegram.** Callback queries also check the chat allowlist. The bot is never polled and its webhook is not mounted, so it is send-only.
- **Plugin IPC.** `SpawnProcess` is not reachable from `serve`.
- **Container.** Distroless, non-root, read-only root filesystem, all capabilities dropped, no-new-privileges, resource limits, loopback-only port.

## 5. Residual risks and recommendations (not fixed)

| ID | Risk | Recommendation |
|---|---|---|
| R-1 | The Gitea runner container holds the host Docker socket (inherent to act_runner). Job containers do not. | Keep the repository private and owner-only; or move the runner to a dedicated VM. |
| R-2 | The dashboard embeds the external TradingView widget script (supply chain, privacy, breaks fully offline use). | Replace it with a local chart, or add a strict CSP `script-src` allowlist. |
| R-3 | `govulncheck`, `gosec` and an image scan (Trivy or Grype) were not run. | Add `go run golang.org/x/vuln/cmd/govulncheck@<pinned>` and an image scan to CI; review the results. |
| R-4 | One shared operator token: no per-user roles or per-client scopes (RD-002 asks for scoped research clients). | Add scoped tokens (read-only, experiment-control, admin) before exposing ATUM beyond localhost. |
| R-5 | No rate limiting on the API (the token is required, so risk is low). | Add a per-token limiter if the API is exposed through a proxy. |
| R-6 | Legacy live adapters (Binance, Bybit, OKX, DEX, MT5) are still compiled in. Orders cannot reach them, but configured keys are held in memory. | Use **read-only** exchange API keys only; consider build-tagging the live order code out of the research build. |
| R-7 | Vault master password handling and key rotation are not reviewed end to end. | Review the `atum init` and vault flows before storing real credentials. |
| R-8 | Independent review: this audit was performed by the same agent that wrote the code. | Run the Codex review (AGENTS.md) on the stack before merging to GitHub `main`. |

**Verdict:** no known unresolved P0 or P1 issue in the fictional-research deployment as configured by default (offline, loopback, token auth). The residual risks above are accepted only by the owner.
