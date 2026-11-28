#!/usr/bin/env bash
# Extended offline soak test of the Docker Compose appliance, with a
# mid-run restart and a backup restored into a fresh stack.
#
#   SOAK_SECONDS   total run time (default 1800)
#   SOAK_EXPERIMENTS number of concurrent experiments (default 4; the
#                  server allows experiments.max_running, default 2, so the
#                  rest must be refused with a capacity error)
#   SOAK_OUT       directory for samples.csv and summary.txt
#
# Every order is fictional; the scripted mock agent makes no inference.
# Needs: docker compose, curl, python3. Exits non-zero on any failure.
set -euo pipefail

PROJECT=${SOAK_PROJECT:-atum-soak}
RESTORE_PROJECT=${PROJECT}-restore
export ATUM_PORT=${SOAK_PORT:-19199}
export ATUM_BIND_HOST=127.0.0.1
SECONDS_TOTAL=${SOAK_SECONDS:-1800}
NEXP=${SOAK_EXPERIMENTS:-4}
OUT=${SOAK_OUT:-./soak-out}
BASE="http://127.0.0.1:${ATUM_PORT}"
mkdir -p "$OUT"
dc() { docker compose -p "$PROJECT" "$@"; }
cleanup() {
  docker compose -p "$PROJECT" down -v --remove-orphans >/dev/null 2>&1 || true
  docker compose -p "$RESTORE_PROJECT" down -v --remove-orphans >/dev/null 2>&1 || true
}
trap cleanup EXIT
fail() { echo "FAIL: $*" | tee -a "$OUT/summary.txt" >&2; dc logs atum > "$OUT/atum.log" 2>&1 || true; exit 1; }
wait_healthy() { # project
  for _ in $(seq 1 90); do
    [ "$(docker compose -p "$1" ps --format '{{.Health}}' atum)" = healthy ] && return 0
    sleep 1
  done
  fail "$1 not healthy"
}
api() { curl -sf -H "Authorization: Bearer $TOKEN" "$@"; }
json() { python3 -c "import json,sys; d=json.load(sys.stdin); print($1)"; }

: > "$OUT/summary.txt"
dc up -d --build >/dev/null 2>&1
wait_healthy "$PROJECT"
TOKEN=$(dc exec -T atum atum auth-token)

IDS=()
for i in $(seq 1 "$NEXP"); do
  id=$(api -H 'Content-Type: application/json' -d "{\"name\":\"soak$i\",\"objective\":\"observe and abstain unless evidence supports a fictional order\",\"venue\":\"paper\",\"symbols\":[\"BTC/USDT\"],\"interval_seconds\":5,\"max_cycles\":10000,\"max_minutes\":600}" \
    "$BASE/api/v1/experiments" | json 'd["id"]')
  IDS+=("$id")
done
started=0 refused=0
for id in "${IDS[@]}"; do
  code=$(curl -s -o /dev/null -w '%{http_code}' -X POST -H "Authorization: Bearer $TOKEN" "$BASE/api/v1/experiments/$id/start")
  if [ "$code" = 200 ]; then started=$((started+1)); else refused=$((refused+1)); fi
done
echo "experiments: $NEXP created, $started started, $refused refused at capacity" | tee -a "$OUT/summary.txt"
[ "$started" -ge 1 ] || fail "no experiment started"

sample() { # phase
  local c rss cpu cycles reconciled
  c=$(dc ps -q atum)
  rss=$(docker top "$c" -o pid,rss | tail -1 | awk '{print $2}')
  cpu=$(docker stats --no-stream --format '{{.CPUPerc}}' "$c" | tr -d '%')
  cycles=$(api "$BASE/api/v1/experiments" | json 'sum(e["cycles"] for e in d)')
  reconciled=$(api "$BASE/api/v1/accounts" | json 'all(a.get("reconciled") for a in d)')
  echo "$(date -u +%FT%TZ),$1,$rss,$cpu,$cycles,$reconciled" >> "$OUT/samples.csv"
  [ "$reconciled" = True ] || fail "ledger not reconciled during $1"
}
echo "time,phase,rss_kib,cpu_pct,total_cycles,reconciled" > "$OUT/samples.csv"
half=$((SECONDS_TOTAL / 2))
end=$((SECONDS + half))
while [ $SECONDS -lt $end ]; do sample before-restart; sleep 30; done

# Restart: running experiments must come back paused (never resumed
# automatically), with a new generation, and resume on request.
gen_before=$(api "$BASE/api/v1/experiments" | json 'sum(e["generation"] for e in d if e["status"]=="running")')
dc restart atum >/dev/null
wait_healthy "$PROJECT"
running=$(api "$BASE/api/v1/experiments" | json 'sum(1 for e in d if e["status"]=="running")')
paused=$(api "$BASE/api/v1/experiments" | json 'sum(1 for e in d if e["status"]=="paused" and "resume explicitly" in e["reason"])')
[ "$running" = 0 ] && [ "$paused" = "$started" ] || fail "after restart: $running running, $paused paused by restart (want 0 and $started)"
reserved=$(api "$BASE/api/v1/experiments" | json 'sum(e["tokens_reserved"] for e in d)')
[ "$reserved" = 0 ] || fail "reservations outstanding after restart: $reserved"
for id in "${IDS[@]}"; do
  st=$(api "$BASE/api/v1/experiments/$id" | json 'd["status"]')
  [ "$st" = paused ] && api -X POST "$BASE/api/v1/experiments/$id/resume" >/dev/null
done
gen_after=$(api "$BASE/api/v1/experiments" | json 'sum(e["generation"] for e in d if e["status"]=="running")')
[ "$gen_after" -gt "$gen_before" ] || fail "generations did not advance across restart ($gen_before -> $gen_after)"
echo "restart: $started experiments paused by restart, resumed with new generations" | tee -a "$OUT/summary.txt"

end=$((SECONDS + SECONDS_TOTAL - half))
while [ $SECONDS -lt $end ]; do sample after-restart; sleep 30; done

# Backup from the running server, then restore into a fresh stack.
for id in "${IDS[@]}"; do api -X POST "$BASE/api/v1/experiments/$id/stop" >/dev/null 2>&1 || true; done
sleep 2
api "$BASE/api/v1/accounts" > "$OUT/accounts-before.json"
dc exec -T atum atum backup /var/lib/atum/backups/soak.db | grep -q "integrity ok" || fail "backup"
dc cp atum:/var/lib/atum/backups/soak.db "$OUT/soak-backup.db" >/dev/null
docker compose -p "$RESTORE_PROJECT" create atum >/dev/null 2>&1
docker run --rm -v "${RESTORE_PROJECT}_atum-data:/data" -v "$(cd "$OUT" && pwd):/b:ro" alpine:3.20 \
  sh -c 'cp /b/soak-backup.db /data/atum.db && rm -f /data/atum.db-wal /data/atum.db-shm && chown 65532:65532 /data/atum.db' \
  || fail "restore copy"
ATUM_PORT=$((ATUM_PORT + 1)) docker compose -p "$RESTORE_PROJECT" up -d >/dev/null 2>&1
wait_healthy "$RESTORE_PROJECT"
RTOKEN=$(docker compose -p "$RESTORE_PROJECT" exec -T atum atum auth-token)
curl -sf -H "Authorization: Bearer $RTOKEN" "http://127.0.0.1:$((ATUM_PORT + 1))/api/v1/accounts" > "$OUT/accounts-restored.json"
python3 - "$OUT/accounts-before.json" "$OUT/accounts-restored.json" <<'EOF' || fail "restored accounts differ"
import json, sys
a, b = (json.load(open(p)) for p in sys.argv[1:3])
strip = lambda d: [{k: v for k, v in x.items() if k not in ("checked_at",)} for x in d]
if strip(a) != strip(b):
    print("before:", a, "\nrestored:", b); sys.exit(1)
EOF
echo "backup and restore: accounts identical after restore into a fresh stack" | tee -a "$OUT/summary.txt"

dc logs atum > "$OUT/atum.log" 2>&1
if grep -E "panic:|DATA RACE|persistence failure" "$OUT/atum.log"; then fail "errors in server log"; fi
python3 - "$OUT/samples.csv" <<'EOF' | tee -a "$OUT/summary.txt"
import csv, sys
rows = list(csv.DictReader(open(sys.argv[1])))
rss = [int(r["rss_kib"]) for r in rows]
cpu = [float(r["cpu_pct"]) for r in rows]
print(f"samples: {len(rows)}; RSS KiB min {min(rss)} max {max(rss)} first {rss[0]} last {rss[-1]}; CPU% max {max(cpu):.2f} mean {sum(cpu)/len(cpu):.2f}; total cycles {rows[-1]['total_cycles']}")
EOF
echo "PASS: soak ${SECONDS_TOTAL}s, restart semantics, reconciliation, backup and restore" | tee -a "$OUT/summary.txt"
