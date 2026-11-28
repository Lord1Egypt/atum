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
