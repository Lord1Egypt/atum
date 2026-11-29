# Deploying ATUM with Docker Compose

ATUM runs as a single self-contained container: the Go engine, the persistent virtual ledger, the API, and the built dashboard. **Every order, position and balance is fictional.** External exchanges can only be read-only price sources, and the execution gateway refuses to send orders to them.

The default setup runs **fully offline**. It uses synthetic quotes and a scripted mock agent, needs no API keys, and makes no outbound connections.

## Quick start

```bash
git clone <repository> atum && cd atum
cp .env.example .env            # defaults are safe and offline
docker compose config --quiet   # validate
docker compose up -d --build
docker compose ps               # wait for "healthy"
docker compose exec atum atum auth-token   # prints the API token
```

Open the dashboard once with the token in the URL fragment, which is never sent to the server. The dashboard stores it and then removes it from the address bar:

```
http://127.0.0.1:9090/#token=<token>
```

Run the scripted offline agent once to see a fictional order go through the gateway:

```bash
TOKEN=$(docker compose exec -T atum atum auth-token)
curl -s -H "Authorization: Bearer $TOKEN" -H 'Content-Type: application/json' \
  -d '{"messages":[{"role":"user","content":"run the fixture"}]}' \
  http://127.0.0.1:9090/api/v1/chat
```

`scripts/smoke-offline.sh` runs the whole check automatically on a spare port and removes its test project afterwards.

## What runs, and how it is locked down

| Item | Setting |
|---|---|
| Image | Distroless `static-debian12:nonroot`, about 25 MB. User `65532`, no shell. |
| Base images | Pinned by multi-arch digest in `Dockerfile` |
| Filesystem | `read_only: true`, with a 16 MB `/tmp` tmpfs. The `atum-data` volume (`/var/lib/atum`) is the only writable state. |
| Privileges | `cap_drop: [ALL]`, `no-new-privileges`, no Docker socket, no host mounts |
| Resources | 512 MB memory, 1 CPU, 256 PIDs, rotated JSON logs (3 × 10 MB) |
| Network | Published on `127.0.0.1` only. No exchanges are configured, so no outbound traffic. |
| Health | `atum healthcheck` (the image has no curl) |
| API auth | Bearer token on every `/api/v1/*` route except health and version, and on `/ws`. Browser origins are allowlisted. |

## Configuration

Settings are applied in this order, each overriding the previous one: built-in defaults, then the container config file `config/docker.yaml` (copied to `/etc/atum/atum.yaml`), then environment variables. `compose.yaml` passes only these variables into the container; there is no blanket `env_file`.

| Variable | Default | Meaning |
|---|---|---|
| `ATUM_BIND_HOST` | `127.0.0.1` | Host address the port is published on (used by Compose) |
| `ATUM_PORT` | `9090` | Host port (Compose); inside the container ATUM always listens on 9090 |
| `ATUM_AUTH_TOKEN` | empty | API token, at least 32 characters. Empty means one is generated in the volume. |
| `ATUM_AUTH_SECRET_FILE` | empty | Path inside the container to a file holding the token. Takes precedence over `ATUM_AUTH_TOKEN`. |
| `ATUM_ALLOWED_ORIGINS` | local origins | Comma-separated browser origins allowed to call the API |
| `ATUM_VIRTUAL_ACCOUNT` | `paper` | Name of the fictional account |
| `ATUM_VIRTUAL_INITIAL_BALANCE` | `10000` | Starting capital, applied **only when the account is first created** |
| `ATUM_VIRTUAL_QUOTE_SOURCE` | `synthetic` | `synthetic`, or the name of a configured read-only exchange |
| `ATUM_AGENT_WATCHLIST` | `BTC/USDT,ETH/USDT` | Symbols the agent uses; they must exist in the quote source |

Other settings, such as risk limits, the synthetic generator, exchanges and the model, live in the YAML file. To change them, mount your own copy read-only with a `compose.override.yaml`:

```yaml
services:
  atum:
    volumes:
      - ./my-atum.yaml:/etc/atum/atum.yaml:ro
```

A literal `ATUM_AUTH_TOKEN` in `.env` is convenient, but a secret file is better. Example with Compose secrets:

```yaml
services:
  atum:
    secrets: [atum_token]
    environment:
      ATUM_AUTH_SECRET_FILE: /run/secrets/atum_token
secrets:
  atum_token:
    file: ./secrets/atum_token   # keep out of git; chmod 600
```

### Several fictional accounts

To give independent agents or experiments their own accounts, list them in your mounted YAML. Each becomes its own virtual venue with an isolated ledger, and all share the read-only quote source:

```yaml
virtual:
  enabled: true
  quote_source: synthetic
  accounts:
    - {name: agent-01, initial_balance: "10000"}
    - {name: agent-02, initial_balance: "10000"}
    - {name: agent-03, initial_balance: "5000", fee_rate: "0.0005"}
```

Names may use letters, digits, `-` and `_` (at most 40 characters, at most 50 accounts). Balances apply only when an account is first created; restarting with changed values never resets an existing account.

### Using real market prices (read-only)

1. Add a read-only market-data exchange to your mounted YAML, for example a Binance entry without trading keys.
2. Set `ATUM_VIRTUAL_QUOTE_SOURCE` to its name.

Orders still go only to the virtual account and are priced at that exchange's observed bid and ask. The container then needs outbound HTTPS to that exchange. Quotes older than 30 seconds are rejected.

## Checking an installation

```bash
docker compose exec atum atum doctor
```

`atum doctor` makes no network calls and never creates accounts, tokens or a missing database. It reports READY, DEGRADED or BLOCKED for each of: configuration and environment overrides, the data directory and free disk space, API token file permissions, database integrity, reconciliation of every fictional account, the quote source for the watchlist, the configured model provider (resolved but not called), and MCP allowlists (including execution tools that will be refused). It exits non-zero if anything is BLOCKED.

## Operating

| Task | Command |
|---|---|
| Logs | `docker compose logs --tail=100 atum` |
| Stop / start | `docker compose stop` / `docker compose start` |
| Upgrade | `git pull && docker compose up -d --build`. State stays in the volume and migrations are versioned. **Take a backup first.** |
| Rotate the generated token | Back up, stop, remove `/var/lib/atum/auth_token` from the volume, start, then read the new one with `auth-token` |

Never use `docker compose down -v` as a routine command: `-v` deletes the volume, including every fictional account and its history.

### Fictional accounts and report export

- `GET /api/v1/accounts` lists each fictional account. Exact decimal balances are given as strings, cost basis per instrument is included, and every request runs a live ledger reconciliation (`reconciled`, and `reconcile_error` if a balance does not match its ledger entries).
- `GET /api/v1/accounts/{id}/orders` returns the fill history; add `?format=csv` for a spreadsheet export. Cells that start with `=`, `+`, `-` or `@` are prefixed with `'` so spreadsheets cannot run them as formulas.

### Backup

```bash
docker compose exec atum atum backup /var/lib/atum/backups/atum-$(date -u +%Y%m%dT%H%M%SZ).db
docker compose cp atum:/var/lib/atum/backups/<file>.db ./backups/
```

`atum backup` uses SQLite `VACUUM INTO`, which takes a transactionally consistent snapshot and is safe while ATUM is serving. Copying the live database file is not safe in WAL mode. Before it reports success, the command checks the copy's integrity and reconciles every virtual account in it. It refuses to overwrite an existing file. Keep copies off the host.

### Restore

1. `docker compose stop atum`
2. Copy the backup into the volume as `atum.db`, and delete any `atum.db-wal` and `atum.db-shm` files there. For example, with a temporary helper container mounting the `atum_atum-data` volume.
3. `docker compose start atum`. On startup ATUM reconciles the account and refuses to start if the ledger doesn't add up.

Verified on 2026-11-28: a backup taken from a running container and restored into a fresh server reproduced the exact balance and position. The account was not re-created.

## Known limitations (this release)

- The synthetic generator restarts its walk from the configured start prices whenever the server restarts, so the price path is not continuous across restarts. Positions and balances are persisted.
- The mock provider is a fixed script, not a model. Real providers are configured under `agent.model`; the provider registry (OpenAI-compatible endpoints, budgets) is gate G4.
- Only MARKET orders on long positions are supported, and every symbol must be priced in the account's quote asset.
- I have built and tested only `linux/amd64`. The Dockerfile honours `TARGETARCH`, but `linux/arm64` builds are NOT RUN.
