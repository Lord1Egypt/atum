#!/usr/bin/env bash
# Offline end-to-end smoke test of the Docker Compose appliance.
# Starts an isolated compose project on a spare port, checks health, auth,
# the dashboard, a scripted fictional order through the execution gateway,
# persistence across restart and a verified backup, then removes the
# project and its test volume. Needs: docker compose, curl, python3.
set -euo pipefail

PROJECT=${SMOKE_PROJECT:-atum-smoke-ci}
export ATUM_PORT=${SMOKE_PORT:-19190}
export ATUM_BIND_HOST=127.0.0.1
BASE="http://127.0.0.1:${ATUM_PORT}"
dc() { docker compose -p "$PROJECT" "$@"; }
cleanup() { dc down -v --remove-orphans >/dev/null 2>&1 || true; }
trap cleanup EXIT
fail() { echo "FAIL: $*" >&2; dc logs atum >&2 || true; exit 1; }

wait_healthy() {
  for _ in $(seq 1 60); do
    [ "$(dc ps --format '{{.Health}}' atum)" = healthy ] && return 0
    sleep 1
  done
  fail "container not healthy"
}

dc up -d
wait_healthy

[ "$(curl -s -o /dev/null -w '%{http_code}' "$BASE/api/v1/system/health")" = 200 ] || fail "health"
curl -s "$BASE/" | grep -q "<title>" || fail "dashboard not served"
[ "$(curl -s -o /dev/null -w '%{http_code}' "$BASE/api/v1/exchanges")" = 401 ] || fail "API reachable without token"
[ "$(curl -s -o /dev/null -w '%{http_code}' -H 'Origin: https://evil.example' "$BASE/api/v1/exchanges")" = 403 ] || fail "foreign origin accepted"

dc exec -T atum atum doctor | tail -1 | grep -q "Overall: READY" || fail "doctor not READY"

TOKEN=$(dc exec -T atum atum auth-token)
AUTH="Authorization: Bearer ${TOKEN}"

curl -s -H "$AUTH" "$BASE/api/v1/exchanges" | python3 -c '
import json,sys; ex=json.load(sys.stdin)
assert [e["name"] for e in ex if e["virtual"]] == ["paper"], ex'

curl -s -H "$AUTH" -H 'Content-Type: application/json' \
  -d '{"messages":[{"role":"user","content":"smoke"}]}' "$BASE/api/v1/chat" | python3 -c '
import json,sys; r=json.load(sys.stdin)
assert r.get("model","").startswith("mock/"), r
assert [t["name"] for t in r["tools_used"]] == ["get_balances","get_price","place_order","get_positions"], r
assert "place_order (ok)" in r["content"], r["content"]' || fail "scripted order"

positions() { curl -s -H "$AUTH" "$BASE/api/v1/positions?exchange=paper"; }
BEFORE=$(positions | python3 -c 'import json,sys; print(sum(p["size"] for p in json.load(sys.stdin)))')
python3 -c "assert float('$BEFORE') > 0" || fail "no position after order"

dc restart atum >/dev/null
wait_healthy
AFTER=$(positions | python3 -c 'import json,sys; print(sum(p["size"] for p in json.load(sys.stdin)))')
[ "$BEFORE" = "$AFTER" ] || fail "position changed across restart: $BEFORE -> $AFTER"

# Autonomous experiment: started once, cycles without chat input, then stopped.
EXP=$(curl -s -H "$AUTH" -H 'Content-Type: application/json' -d '{"name":"smoke","objective":"observe BTC and abstain unless there is evidence","venue":"paper","symbols":["BTC/USDT"],"interval_seconds":5,"max_cycles":3,"max_minutes":5}' "$BASE/api/v1/experiments" | python3 -c 'import json,sys; print(json.load(sys.stdin)["id"])') || fail "create experiment"
curl -s -H "$AUTH" -X POST "$BASE/api/v1/experiments/$EXP/start" | grep -q '"running"' || fail "start experiment"
for _ in $(seq 1 30); do
  N=$(curl -s -H "$AUTH" "$BASE/api/v1/experiments/$EXP/events" | python3 -c 'import json,sys; print(sum(1 for e in json.load(sys.stdin) if e["kind"]=="cycle"))')
  [ "$N" -ge 1 ] && break
  sleep 1
done
[ "${N:-0}" -ge 1 ] || fail "no autonomous cycle"
curl -s -H "$AUTH" -X POST "$BASE/api/v1/experiments/$EXP/stop" | grep -q '"stopped"' || fail "stop experiment"

curl -s -H "$AUTH" "$BASE/api/v1/accounts" | python3 -c '
import json,sys; a=json.load(sys.stdin)
assert len(a) == 1 and a[0]["reconciled"] and a[0]["fictional"], a' || fail "accounts API"
ACCT=$(curl -s -H "$AUTH" "$BASE/api/v1/accounts" | python3 -c 'import json,sys; print(json.load(sys.stdin)[0]["id"])')
curl -s -H "$AUTH" "$BASE/api/v1/accounts/$ACCT/orders?format=csv" | head -1 | grep -q "^order_id," || fail "orders CSV export"

dc exec -T atum atum backup /var/lib/atum/backups/smoke.db | grep -q "integrity ok" || fail "backup"
if dc logs atum 2>&1 | grep -qF "$TOKEN"; then fail "token found in logs"; fi

echo "PASS: offline smoke (doctor, health, auth, origin, dashboard, scripted fictional order, restart persistence, autonomous experiment, accounts and CSV export, backup, no token in logs)"
