# Continuous integration

`.github/workflows/ci.yml` runs on GitHub and on the Gitea development repository (Gitea Actions reads `.github/workflows`).

| Job | GitHub | Gitea (self-hosted runner) |
|---|---|---|
| `go`: `go mod verify`, `go vet`, `go test -race`, build | yes | yes |
| `bun`: dashboard build, CLI and plugin-runtime tests | yes | yes |
| `docker`: Compose config, image build, `scripts/smoke-offline.sh` | yes | skipped (no Docker socket for jobs) |

The workflow has read-only permissions, uses no secrets, and pins actions by commit SHA.

## Gitea runner

The runner is `atum-laptop-wsl` (gitea/act_runner 0.2.13), registered to the repository `lord1egypt/atum` only. It runs as the Docker container `atum-runner` with `restart: unless-stopped`; its state lives in `~/atum-runner/`, and the registration token file is mode 600.

- Jobs run in throwaway `catthehacker/ubuntu:act-24.04` containers with 4 GiB memory, 2 CPUs and 1024 PIDs, at most one job at a time, and **without the Docker socket** (`docker_host: "-"`), so CI code cannot control the host's Docker.
- The runner container itself needs the socket to start job containers. That is inherent to act_runner; keep the runner on a trusted machine and the repository private.

Moving the runner to ThothOS (arm64) needs SSH access there, which this laptop's key does not have. Copy `~/atum-runner/config.yaml` and the token, then run the same `docker run` with the arm64 image. Expect Go race tests on the phone to be slow.
