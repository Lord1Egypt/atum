# ATUM security audit (RD-002 G7A)

> **Revision 2 (2026-11-28, PR #4 remediation).** Section 6 adds the pinned scanner results (govulncheck, gosec, staticcheck, gitleaks, Trivy, hadolint, SBOM) and the security fixes made after the independent review of PR #4. Rows in sections 1 and 5 that this revision supersedes are marked. The original verdict below missed several P1 defects that the independent review then found (budget overshoot, cross-account access, overlapping workers, phantom stop-losses, quote mismatch, historical pagination); see AUDIT-FINDINGS.json.

**Date:** 2026-11-28 · **Auditor:** Claude Code (developer role; independent Codex review still required per AGENTS.md) · **Scope:** the full stacked change set on Gitea (#1 to #27) plus the untouched legacy code it depends on.

This is an evidence-based assessment, not a guarantee. No "cannot be hacked" claim is made. Severity follows AGENTS.md (P0 to P3).

## 1. Method

| Check | Tool / method | Result |
|---|---|---|
| Secret scan, all 46 commits plus the 4,405-file strategy library | `git grep` over every revision for OpenAI/Anthropic, GitHub, AWS, Slack and Telegram token patterns, private-key blocks, and hardcoded `api_key/secret/password = "…"` literals | PASS: nothing found |
| JS dependencies (dashboard, CLI, plugin runtime) | `bun audit` (bun 1.3.14) | dashboard 23 advisories (11 high), all build-time, fixed to 0; CLI and plugin runtime 0 |
| Go dependencies | manual version review of `go.mod`; toolchain patch level | stdlib 14 patch releases behind, fixed (S-01); module versions current |
| `govulncheck`, `gosec`, container image scan | — | NOT RUN in revision 1; **run in revision 2**, see §6 |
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
| R-2 | ~~The dashboard embeds the external TradingView widget script.~~ **Resolved in revision 2** (A12): widget removed, strict same-origin CSP. | — |
| R-3 | ~~Scanners not run.~~ **Resolved in revision 2**: pinned scanners run locally and in CI (§6). | — |
| R-4 | One shared operator token: no per-user roles or per-client scopes (RD-002 asks for scoped research clients). | Add scoped tokens (read-only, experiment-control, admin) before exposing ATUM beyond localhost. |
| R-5 | No rate limiting on the API (the token is required, so risk is low). | Add a per-token limiter if the API is exposed through a proxy. |
| R-6 | Legacy live adapters (Binance, Bybit, OKX, DEX, MT5) are still compiled in. Orders cannot reach them, but configured keys are held in memory. | Use **read-only** exchange API keys only; consider build-tagging the live order code out of the research build. |
| R-7 | Vault master password handling and key rotation are not reviewed end to end. | Review the `atum init` and vault flows before storing real credentials. |
| R-8 | Independent review: this audit was performed by the same agent that wrote the code. | Run the Codex review (AGENTS.md) on the stack before merging to GitHub `main`. |

**Revision 1 verdict (superseded):** no known unresolved P0 or P1 issue. The independent review proved this wrong; see the revision 2 verdict in §6.5.

## 6. Revision 2: scanner results and PR #4 remediation (2026-11-28)

### 6.1 Tools (all version-pinned)

| Check | Tool and version | Result after fixes | Notes |
|---|---|---|---|
| Go vulnerabilities (call graph) | govulncheck v1.10.0, run with Go 1.26.11 | **No vulnerabilities found** (exit 0) | Before: 1 reachable (GO-2026-6278, gorilla/websocket), 3 in imported chi packages, 18 module-level |
| Go static analysis | staticcheck v0.8.2 | **exit 0** | Fixed: unused code, deprecated `strings.Title`, nil contexts in tests |
| Go security lint | gosec v2.30.0 | 129 findings, all triaged (§6.3); report-only in CI | Fixed G112 (slow-header DoS) and the material G104 cases |
| Secret scan | gitleaks v8.28.0 (`dir` and 60-commit `git` modes) | working tree: **no leaks found** | 5 third-party credentials redacted in the strategy library; they remain in history (§6.4) |
| Filesystem vulnerabilities and misconfiguration | Trivy 0.67.2 `fs` (strategy library and node_modules skipped) | **0** | Before: CVE-2026-114437 (chi < 5.4.0) |
| Container image | Trivy 0.67.2 `image` | **0** (debian 13.8 base and Go binary) | Before: outdated ca-certificates and tzdata in the distroless debian12 base |
| Dockerfile | hadolint v2.14.0 | 0 findings | |
| Compose | `docker compose config -q`; Trivy misconfig | valid; 0 | |
| JavaScript dependencies | `bun audit` (bun 1.3.14) in cli and plugins/runtime | 0 vulnerabilities | |
| SBOM | Trivy CycloneDX of `atum:local` | generated (24 components); a CI artifact on GitHub | |

### 6.2 Security fixes in revision 2

| Commit | Finding | Fix |
|---|---|---|
| f79e274 | Go 1.25 is out of upstream support (1.27 and 1.26 are current); vulnerable chi, gorilla/websocket, x/crypto, x/net, x/sys. The fixed x/crypto and x/net need Go 1.26. | Go 1.26.0 / toolchain go1.26.11, upgraded modules. **Owner may veto**: reverting needs reverting the module upgrades too, which reintroduces module-level advisories. |
| 6f19e27 | chi CVE-2026-114437; stale distroless debian12 base | chi v5.4.0; `static-debian13:nonroot` pinned by digest |
| 33e90ca | MCP stdio servers inherited every parent secret (provider keys, operator token); HTTP MCP ignored cancellation | Minimal environment, caller context, argument and concurrency limits |
| a83245f | Third-party TradingView script beside the operator token; token in localStorage; token in the WebSocket URL; weak CSP; Google Fonts | Local chart, sessionStorage, single-use 30 s WebSocket tickets, strict same-origin CSP |
| dd8234c | Sub-agent inference billed but unmetered | Durable daily budget; unmetered calls refused |
| 4322e6d | No `ReadHeaderTimeout`; request path logged unescaped; malformed tool arguments executed with empty input; audit chain silently restarted on a read error; Binance parse errors became zero prices | Fixed, with tests where practical |
| c49cea5 | Third-party credentials in imported strategy files | Redacted in the working tree |

### 6.3 gosec triage (remaining 129 findings)

| Rule | Count | Assessment |
|---|---|---|
| G104 unchecked errors | 95 | Reviewed. Deferred `Close`/`Rollback`, best-effort JSON responses to clients, WebSocket deadline setters, alert bookkeeping and interactive setup parsing. None affects accounting, authorization or execution. Cases that did were fixed (§6.2). |
| G101 hardcoded credentials | 7 | False positive: environment-variable *names* in the provider registry. |
| G304, G703 file paths from variables | 11 | Operator-supplied paths (config, vault, backup destination, token file); static serving is confined and tested (`static.go`: dotfiles and `filepath.Rel` check). Not reachable from the network or the model. |
| G404 math/rand | 5 | Deterministic simulation seeds (synthetic quotes, what-if, optimizer); not security-relevant. |
| G115 integer conversion | 3 | Checked: Units formatting, dataset hashing, disk-free statistics; no overflow path with valid inputs. |
| G204 subprocess with variable | 3 | MCP servers, plugin bridge and MT5 bridge launched from operator configuration by design; the plugin bridge is not reachable from `serve`. |
| G118, G202, G301, G306, G706 | 5 | Shutdown deliberately uses a fresh context; SQL builds placeholders only; `config/` 0755 and evaluation reports 0644 contain no secrets; the remaining log-injection report is a taint-analysis false positive (path is `%q`-quoted and Go rejects control characters in methods). |

### 6.4 Residual risks added in revision 2

| ID | Risk | Recommendation |
|---|---|---|
| R-9 | Third-party credentials (an Alpha Vantage key, four webhook signal tokens) remain in git history (commits 9a081be0, 8e86e478). | Owner decision: rewrite history before any public release, and tell the upstream authors. |
| R-10 | External MCP tools cannot be proven read-only by name or annotation. | Use provider-side read-only credentials and approve each allowlisted tool. |
| R-11 | The operator token has no expiry or rotation API; it sits in sessionStorage, readable by script in the page. | The strict CSP lowers the XSS risk; add scoped, expiring tokens before any exposure beyond localhost (R-4). |
| R-12 | `gorilla/websocket` is pinned to an untagged upstream commit (the fix for GO-2026-6278) until a release exists. | Move to the first tagged release that contains it. |
| R-13 | govulncheck evaluates the standard library of the Go version it runs with (1.26.11); the project and image use the same version. | Keep CI on `go-version-file: go.mod`. |
| R-14 | 244 strategy-library files do not match the sha256 recorded in `_manifest.json`. | Re-fetch from the recorded commits before relying on provenance; never execute library code outside a sandbox. |

### 6.5 Revision 2 verdict

The confirmed P1 findings of the independent review are fixed with regression tests, and the pinned scanners report no unresolved known vulnerability in the Go code, the container image or the JavaScript dependencies. Open items: R-1, R-4 to R-7, R-9 to R-14. This is the developer's assessment and needs independent re-review. It does not approve public deployment.

## 7. Revision 3: second review round (R01–R07), 2026-11-28

### 7.1 Changes

| Finding | Change | Commit |
|---|---|---|
| R01 | Capability-based, fail-closed tool authorization. Unknown names are denied and never forwarded to MCP; external tools are recognized only by exact registration; experiments need per-tool approval | 4c81212 |
| R02 | One risk evaluation for preview and execution; aggregate symbol exposure; fee-inclusive cash; idempotent replay before evaluation | fad4d8b |
| R03 | Global durable daily model budget (tokens, optional USD) on every inference path, combined with per-experiment and sub-agent budgets; unmetered requests refused; serve refuses to start without the global meter | 982ce2b, b500600 |
| R04 | Orders from a stale or stopped run refused (generation checked in the database before each order); no negative or double settlement | 4c81212 |
| R05 | MCP servers connect only with `attest_read_only` and an allowlist; per-call audit records without content | bbe5ecf |
| R06 | Strategy library verified against upstream; 4 files quarantined; never executed (guard test) | 1fd7600 |
| N18 | Strategies could read future bars through slice capacity; the engine now uses full slice expressions | 83f57e9 |

### 7.2 Scanner results at the final head of this round

Same pinned tools as §6.1.
- govulncheck: no vulnerabilities.
- staticcheck: clean.
- gosec: 130 findings, the same classes as §6.3; the one new G104 was fixed in b500600.
- gitleaks `dir`: no leaks.
- Trivy `fs` and `image`: 0.
- hadolint: clean.
- Compose config: valid.
- SBOM (CycloneDX): 25 components.
- `bun audit` (web, cli, plugins/runtime): 0.

### 7.3 Historical credential exposure (R07, open)

**Status:** the working tree contains no exposed credentials (gitleaks `dir`: no leaks found). The git history scan still reports the same 6 findings:

| Commit | File | Kind | Owner of the secret |
|---|---|---|---|
| 9a081be0 | `strategy-library/pine/strategy/theonetrade_pynecore-strategies/super_8_30m_btc_zFPZofwt.pine` (4 occurrences) | webhook signal token of a third-party trading-bot service | upstream author of `theonetrade/pynecore-strategies` |
| 8e86e478 | `strategy-library/python/backtrader/EHubert_PythonBacktesting/PullAndPlot.py` | Alpha Vantage API key | upstream author of `EHubert/PythonBacktesting` |
| e256d974 | `internal/api/auth_test.go` | fixed dummy test token, not a credential | — (marked `gitleaks:allow` since) |

The values are not reproduced anywhere in this repository's documents. They were never tested, used or transmitted.

These credentials belong to third parties and were already public in their upstream repositories. ATUM cannot revoke them. The exposure that ATUM adds is redistribution.

**Plan. Each step needs owner authorization; none has been executed.**
1. **Notify the upstream authors**, via a private channel such as a GitHub security advisory or email, not a public issue. Name the files and commits, without values, and ask them to revoke and rotate.
2. **Decide on a history rewrite** of this repository (GitHub and Gitea), using `git filter-repo --replace-text` with an expressions file kept outside the repository:
   - It changes every later commit SHA, so open PRs, including PR #4, need rebasing or re-creation.
   - All clones must be re-cloned.
   - GitHub may keep cached views of old commits until support purges them.
3. **Alternative, if no rewrite:** treat the history as containing public third-party secrets, and keep the repository private until the upstream authors confirm revocation.
4. **Verify** with `gitleaks git` that the history is clean (only the allowed test constant remains), and record the result in TEST-EVIDENCE.md.

### 7.4 Residual risks (revision 3)

- **R-1** (Gitea runner holds the Docker socket), **R-4 and R-11** (single token, no expiry), **R-5**, **R-6** and **R-7** remain.
- **R-9 / R-14** are now R07 (open) and R06 (resolved).
- **R-10** is reduced by the attestation gate and audit records, but still relies on the operator's attestation.
- **New R-15:** the TypeScript plugin runtime contains its own LLM clients without ATUM's budgets. It is not launched by ATUM and must stay disabled unless metered.
- **New R-16:** budgets are enforced by ATUM from request bounds and reported usage. Only a provider-side spend limit is an external billing guarantee; set one for every key.
