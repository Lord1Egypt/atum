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
