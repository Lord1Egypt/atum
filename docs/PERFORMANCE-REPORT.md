# ATUM performance report

**Date:** 2026-11-28 · **Revision measured:** branch `claude/pr4-remediation` (image built from commit `6f19e27` or later; no runtime code changed afterwards) · **Host:** laptop, WSL2 (Linux 6.18), amd64, Docker 29.9.3.

Everything here was measured on one development laptop with the offline Compose stack (synthetic quotes, scripted mock agent). The figures describe that setup only. They do not predict behaviour on ThothOS ARM64 hardware, with real models or with live market data.

## 1. Measurements

| Metric | Value | How it was measured |
|---|---|---|
| Image size (amd64) | 26.5 MB (26,463,437 bytes) | `docker image inspect atum:local` |
| Image size (arm64) | 6.3 MB as reported by the containerd image store (compressed layers) | `docker buildx build --platform linux/arm64 --load`; the two numbers are not directly comparable |
| Binary size (linux/arm64, not stripped) | 18.4 MB | `CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build -trimpath` |
| Runtime user | 65532:65532 (distroless nonroot) | `docker image inspect` |
| Idle RSS of `atum serve` | 16.2 MiB (16,540 KiB) | `docker top <container> -o pid,rss` after 2 minutes idle |
| Idle memory as reported by `docker stats` | 3.3 to 3.6 MiB | 6 samples, 4 s apart. `docker stats` subtracts reclaimable memory on this host and underreports; use the RSS figure |
| Idle CPU | 0.00 to 0.13 % | `docker stats`, 6 samples |
| Two concurrent experiments (5 s interval, mock agent) | CPU 0.00 to 7.1 % (one sample at 7.1 %, the rest at or below 0.12 %); `docker stats` memory 4.8 to 6.9 MiB | 12 samples over 48 s with 2 running experiments (11 cycles each in that period) |
| Data volume after the run | 1.9 MB | `du -sh` on the data volume |
| Go race test suite | 45 s wall time, 645 tests and subtests pass in 33 packages | `go test -race -count=1 -json ./...` |
| Statement coverage | 59.9 % overall (risk 92.6 %, execution 84.3 %, experiment 81.3 %, ledger 72.1 %, agent 57.2 %, cmd/atum 7.3 %, exchange adapters 9 to 23 %) | `go test -coverprofile` |
| ARM64 under emulation | server starts, health 200, unauthenticated request 401, authenticated 200 | `docker run --platform linux/arm64` (QEMU user-mode emulation) |

## 2. What was not measured

- **Peak memory and long-running growth.** No soak test longer than a few minutes was run. A multi-hour run with ten experiments and periodic restarts is still needed (RD-002 G7).
- **Real model latency and token use.** The mock agent makes no inference; experiments recorded 0 tokens, as expected.
- **Ten parallel sessions.** `experiments.max_running` defaults to 2; ten sessions were not demonstrated.
- **Physical ARM64 hardware.** The ARM64 results come from cross-compilation and QEMU emulation, which prove the build and basic startup, not device compatibility or performance.
- **Database growth under months of events.** The experiment event table and the ledger are append-only; no retention policy exists yet.

## 3. Observations and optimization opportunities

- The footprint is small: about 16 MiB resident and near-zero idle CPU with SQLite in WAL mode. Nothing here currently justifies Redis, Postgres or extra services.
- The per-request budget meter adds one guarded SQLite `UPDATE` before and one transaction after each provider request. At model-call rates (seconds per call) this cost is negligible; it was not separately benchmarked.
- Mock experiment cycles spend most of their time sleeping between intervals. The CPU sample at 7.1 % coincided with cycles from both experiments landing in the same second.
- The emulated ARM64 image build took more than 10 minutes, mostly the dashboard build under QEMU. Building the dashboard once on the native platform (`--platform=$BUILDPLATFORM` for the web stage) would shorten ARM64 builds; this was not changed in this remediation.
