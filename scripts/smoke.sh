#!/usr/bin/env bash
# End-to-end smoke test against a running stack (`make up`).
# Checks health, devices reporting, the history API, SSE through nginx,
# the dashboard being served, and that the database holds no duplicate rows.
set -euo pipefail
cd "$(dirname "$0")/.."
API=${API:-http://localhost:${BACKEND_PORT:-8081}}
WEB=${WEB:-http://localhost:${WEB_PORT:-8080}}
pass() { printf "  \033[32mok\033[0m   %s\n" "$1"; }
fail() { printf "  \033[31mFAIL\033[0m %s\n" "$1"; exit 1; }

echo "smoke test: api=$API web=$WEB"
curl -fsS "$API/readyz" | grep -q '"mqtt":true' && pass "backend ready (database + MQTT)" || fail "backend not ready"

n=0
for _ in $(seq 1 30); do
  n=$(curl -fsS "$API/api/devices" | python3 -c 'import json,sys; print(sum(1 for d in json.load(sys.stdin)["devices"] if d.get("last")))')
  [ "$n" -ge 1 ] && break
  sleep 2
done
[ "$n" -ge 1 ] && pass "$n device(s) reporting" || fail "no device reported within 60 s"

pts=$(curl -fsS "$API/api/devices/sensor-001/telemetry?window=1h" | python3 -c 'import json,sys; print(len(json.load(sys.stdin)["points"]))')
[ "$pts" -ge 1 ] && pass "history API returns $pts points for sensor-001" || fail "no history for sensor-001"

events=$(curl -sN --max-time 12 "$WEB/api/stream" | grep -c '^event: telemetry' || true)
[ "$events" -ge 1 ] && pass "SSE through nginx delivered $events live events in 12 s" || fail "no SSE events through nginx"

curl -fsS "$WEB/" | grep -q '<div id="root">' && pass "dashboard served by nginx" || fail "dashboard not served"

dups=$(docker compose exec -T timescaledb psql -U "${POSTGRES_USER:-iot}" -d "${POSTGRES_DB:-iot}" -Atc \
  "select count(*) - count(distinct (device_id, ts)) from telemetry")
[ "$dups" = "0" ] && pass "no duplicate rows in telemetry" || fail "$dups duplicate rows"
echo "all checks passed"
