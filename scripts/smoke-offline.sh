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

dc exec -T atum atum backup /var/lib/atum/backups/smoke.db | grep -q "integrity ok" || fail "backup"
if dc logs atum 2>&1 | grep -qF "$TOKEN"; then fail "token found in logs"; fi

echo "PASS: offline smoke (health, auth, origin, dashboard, scripted fictional order, restart persistence, backup, no token in logs)"
