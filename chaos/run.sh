#!/usr/bin/env bash
# Failure tests against the local dev stack (deploy/docker-compose.yml) and a throwaway API
# instance on the load-test database. Each scenario stops or kills something and asserts what the
# API does. It changes only the load-test database and always restores the stopped services.
#
#   1. make up                         (dev stack running)
#   2. load database seeded            (loadtest/seed.sql, see loadtest/README.md)
#   3. chaos/run.sh [scenario ...]     (no arguments = all)
set -uo pipefail

ROOT="$(cd "$(dirname "$0")/.." && pwd)"
COMPOSE=(docker compose -f "$ROOT/deploy/docker-compose.yml")
PG=callcenter-postgres-1
LOAD_DB=callcenter_load
API_A=http://localhost:18081
API_B=http://localhost:18082
KEY=wk_LoadTestKey00000000001
AGENT_TOKEN=lt-agent-5   # agent 5 belongs to department 1, the widget's department
BIN="${API_BIN:-/tmp/cc-api-chaos}"

pass=0; fail=0
ok()   { echo "  PASS  $*"; pass=$((pass + 1)); }
bad()  { echo "  FAIL  $*"; fail=$((fail + 1)); }
check() { local desc="$1"; shift; if "$@"; then ok "$desc"; else bad "$desc"; return 1; fi; }

# Random client address (od, not $RANDOM: bash 3.2 repeats $RANDOM inside $(...)).
ip() { od -An -N3 -tu1 /dev/urandom | awk 'NF {printf "10.%d.%d.%d", $1 % 250, $2 % 250, 1 + $3 % 250}'; }
psql_load() { docker exec -i "$PG" psql -U callcenter -d "$LOAD_DB" -qAt "$@"; }
sql_platform() { printf "BEGIN; SELECT set_config('app.platform','on',true) \\\\g /dev/null\n%s;\nCOMMIT;\n" "$1" | psql_load 2>/dev/null | grep -v '^COMMIT$' | grep -v '^BEGIN$'; }
code()  { curl -s -o /dev/null -w '%{http_code}' --max-time 10 "$@"; }
agent() { # agent METHOD PATH [BASE]
  curl -s --max-time 10 -X "$1" -H "Authorization: Bearer $AGENT_TOKEN" -H "X-Forwarded-For: 10.200.1.1" -H 'Content-Type: application/json' "${3:-$API_A}$2"
}
# A widget refuses calls when no agent is available, so every scenario needs one online.
agent_online() {
  curl -s --max-time 10 -X PUT -H "Authorization: Bearer $AGENT_TOKEN" -H "X-Forwarded-For: 10.200.1.1" -H 'Content-Type: application/json' -d '{"status":"available"}' "${1:-$API_A}/v1/agent/presence" >/dev/null
  curl -s --max-time 10 -X POST -H "Authorization: Bearer $AGENT_TOKEN" -H "X-Forwarded-For: 10.200.1.1" "${1:-$API_A}/v1/agent/presence/heartbeat" >/dev/null
}
create_call() { # prints "<http_code> <body>"
  agent_online "${1:-$API_A}"
  local out; out=$(curl -s --max-time 15 -w '\n%{http_code}' -X POST -H "X-Forwarded-For: $(ip)" -H 'Content-Type: application/json' \
    -d '{"name":"Chaos","phone":"+15550000000","consent":true}' "${1:-$API_A}/v1/public/widgets/$KEY/calls")
  echo "$(echo "$out" | tail -1) $(echo "$out" | sed '$d')"
}
wait_for() { # wait_for SECONDS cmd...
  local t=$1; shift; local end=$((SECONDS + t)); while ((SECONDS < end)); do "$@" >/dev/null 2>&1 && return 0; sleep 1; done; return 1
}
call_creates() { [[ "$(create_call "${1:-$API_A}" | cut -d' ' -f1)" == 201 ]]; }
recording_is() { [[ "$(sql_platform "SELECT status FROM recordings WHERE call_id='$1'" | tail -1)" == "$2" ]]; }
queued_call_is_offered() { agent_online; [[ "$(agent GET /v1/agent/session | jq -r '.offer.call_id // empty')" == "$1" ]]; }
ready_code() { code "${1:-$API_A}/readyz"; }
ready_is() { [[ "$(ready_code "${2:-$API_A}")" == "$1" ]]; }

start_api() { # start_api PORT METRICS_PORT
  # exec makes the subshell the API process itself, so its pid is the one to kill.
  (cd "$ROOT/backend" && set -a && . ./.env && set +a && \
   export HTTP_ADDR=":$1" METRICS_ADDR=":$2" TRUSTED_PROXIES='0.0.0.0/0,::/0' LIMIT_LIVE_CALLS_PER_TENANT=5000 \
   DATABASE_URL="postgres://callcenter_app:callcenter_app@localhost:55432/$LOAD_DB?sslmode=disable" && \
   exec "$BIN" > "/tmp/cc-chaos-$1.log" 2>&1) &
  echo $! > "/tmp/cc-chaos-$1.pid"
}
stop_api() { # stop_api PORT [kill-signal]
  local pid; [[ -f "/tmp/cc-chaos-$1.pid" ]] || return 0
  pid=$(cat "/tmp/cc-chaos-$1.pid"); kill ${2:-} "$pid" 2>/dev/null; wait "$pid" 2>/dev/null; rm -f "/tmp/cc-chaos-$1.pid"
}

# The recorder is CPU-hungry on a laptop; scenarios that start while it is still finishing the
# previous one's recordings measure the machine, not the API. Wait until it is quiet.
egress_idle() {
  local cpu; cpu=$(docker stats --no-stream --format '{{.CPUPerc}}' callcenter-egress-1 2>/dev/null | tr -d '%')
  awk -v c="${cpu:-100}" 'BEGIN { exit !(c < 15) }'
}
reset_state() {
  sql_platform "DELETE FROM calls WHERE room_name NOT LIKE 'seed-%' AND room_name NOT LIKE 'small-%' AND room_name NOT LIKE 'poll-%'; UPDATE agent_presence SET status='offline'" >/dev/null
  wait_for 120 egress_idle || echo "  note: the recorder was still busy; timings below may be inflated"
}
restore_all() { "${COMPOSE[@]}" up -d >/dev/null 2>&1; }
cleanup() { restore_all; stop_api 18081; stop_api 18082; }
trap cleanup EXIT

# ---------------------------------------------------------------------------------------------

s_postgres_restart() {
  echo "Postgres stops and comes back"
  "${COMPOSE[@]}" stop postgres >/dev/null 2>&1
  check "healthz stays up while the database is down" test "$(code $API_A/healthz)" = 200
  check "readyz reports not ready while the database is down" ready_is 503
  local down; down=$(create_call); check "a caller gets a clean server error, not a hang (got ${down%% *})" bash -c "[[ ${down%% *} == 5* ]]"
  "${COMPOSE[@]}" start postgres >/dev/null 2>&1
  check "readyz recovers without restarting the API" wait_for 60 ready_is 200
  local r; r=$(create_call); check "call creation answers 201 after recovery (got ${r%% *})" test "${r%% *}" = 201
}

s_livekit_down() {
  echo "LiveKit (media server) is down"
  reset_state
  "${COMPOSE[@]}" stop livekit >/dev/null 2>&1
  sleep 6 # the degraded probe is cached for a few seconds
  local r; r=$(create_call)
  check "call creation fails instead of queueing a call nobody can join (got ${r%% *})" bash -c "[[ ${r%% *} != 201 ]]"
  sleep 1
  local queued; queued=$(sql_platform "SELECT count(*) FROM calls WHERE status='queued' AND room_name LIKE 'call-%'" | tail -1)
  check "no call is left queued (queued=$queued)" test "${queued:-x}" = 0
  local reason; reason=$(sql_platform "SELECT end_reason FROM calls WHERE room_name LIKE 'call-%' ORDER BY created_at DESC LIMIT 1" | tail -1)
  check "the call is marked failed with reason media_unavailable (got '$reason')" test "$reason" = media_unavailable
  check "readyz stays 200 and names media as degraded" bash -c "curl -s $API_A/readyz | jq -e '.status==\"ok\" and (.degraded|index(\"media\"))' >/dev/null"
  "${COMPOSE[@]}" start livekit >/dev/null 2>&1
  check "calls work again once LiveKit is back" wait_for 45 call_creates
}

s_minio_down() {
  echo "MinIO (object storage) is down"
  "${COMPOSE[@]}" stop minio >/dev/null 2>&1
  sleep 6 # the degraded probe is cached for a few seconds
  check "readyz stays 200 and names storage as degraded" bash -c "curl -s $API_A/readyz | jq -e '.status==\"ok\" and (.degraded|index(\"storage\"))' >/dev/null"
  local r; r=$(create_call); check "calls still start (got ${r%% *})" test "${r%% *}" = 201
  "${COMPOSE[@]}" start minio >/dev/null 2>&1
  check "readyz clears the storage warning" wait_for 30 bash -c "curl -s $API_A/readyz | jq -e '(.degraded|index(\"storage\")) == null' >/dev/null"
}

s_redis_down() {
  echo "Redis is down (used by LiveKit and Egress only)"
  "${COMPOSE[@]}" stop redis >/dev/null 2>&1
  sleep 2
  check "the API stays ready" ready_is 200
  check "healthz stays up" test "$(code $API_A/healthz)" = 200
  "${COMPOSE[@]}" start redis >/dev/null 2>&1
  "${COMPOSE[@]}" restart livekit egress >/dev/null 2>&1
  check "calls work again after Redis and LiveKit are restored" wait_for 60 call_creates
}

# Takes the agent through one call: available -> offer -> accept. Prints the call id.
answer_one_call() {
  reset_state
  local r; r=$(create_call); local body=${r#* }
  CALL_ID=$(echo "$body" | jq -r .call_id)
  local offer=""
  for _ in $(seq 1 20); do
    offer=$(agent GET /v1/agent/session | jq -r '.offer.id // empty'); [[ -n "$offer" ]] && break; sleep 0.5
  done
  [[ -n "$offer" ]] || return 1
  [[ "$(code -X POST -H "Authorization: Bearer $AGENT_TOKEN" -H 'X-Forwarded-For: 10.200.1.1' "$API_A/v1/agent/offers/$offer/accept")" == 200 ]]
}

s_egress_down() {
  echo "Egress (recorder) is down"
  "${COMPOSE[@]}" stop egress >/dev/null 2>&1
  check "an agent can still accept the call" answer_one_call
  local st; st=$(sql_platform "SELECT status FROM calls WHERE id='$CALL_ID'" | tail -1)
  check "the call is active (got $st)" test "$st" = active
  check "the recording is marked failed" wait_for 60 recording_is "$CALL_ID" failed
  check "the agent can end the call normally" test "$(code -X POST -H "Authorization: Bearer $AGENT_TOKEN" -H 'X-Forwarded-For: 10.200.1.1' "$API_A/v1/agent/calls/$CALL_ID/end")" = 204
  "${COMPOSE[@]}" start egress >/dev/null 2>&1
}

s_api_killed() {
  echo "API process is killed (kill -9) during a call"
  answer_one_call || { bad "setup: could not answer a call"; return; }
  local r queued_id; r=$(create_call); queued_id=$(echo "${r#* }" | jq -r .call_id) # waits: the only agent is on the first call
  check "a second caller can queue while the agent is busy (got ${r%% *} ${r#* })" test "${r%% *}" = 201 || { curl -s localhost:19091/metrics | grep rate_limit_rejections_total | sed 's/^/        /'; return; }
  stop_api 18081 -9; sleep 1
  check "readyz is unreachable while the process is dead" test "$(code $API_A/readyz)" != 200
  start_api 18081 19091
  check "the API restarts and becomes ready" wait_for 30 ready_is 200
  local st; st=$(sql_platform "SELECT status FROM calls WHERE id='$CALL_ID'" | tail -1)
  check "the answered call survived (status $st)" test "$st" = active
  check "the agent can end the surviving call" test "$(code -X POST -H "Authorization: Bearer $AGENT_TOKEN" -H 'X-Forwarded-For: 10.200.1.1' "$API_A/v1/agent/calls/$CALL_ID/end")" = 204
  check "the call that was waiting is offered to the agent after the restart" wait_for 30 queued_call_is_offered "$queued_id" \
    || sql_platform "SELECT 'call', status, queued_at FROM calls WHERE id='$queued_id'; SELECT 'presence', status, last_heartbeat_at, consecutive_timeouts FROM agent_presence WHERE user_id='00000000-0000-7000-8000-00000000b005'; SELECT 'offer', outcome, expires_at FROM call_offers WHERE call_id='$queued_id'" | sed 's/^/        /'
}

s_two_instances() {
  echo "Two API instances share one database"
  reset_state
  start_api 18082 19092
  check "the second instance becomes ready" wait_for 30 ready_is 200 $API_B
  # Callers use A, agents use B: every dispatch decision is made by whichever instance triggers it.
  docker run --rm -i -e SCENARIO=call_flow -e BASE_URL=http://host.docker.internal:18081 -e AGENT_BASE_URL=http://host.docker.internal:18082 \
    grafana/k6:0.57.0 run --quiet --no-color - < "$ROOT/loadtest/k6/scenarios.js" > /tmp/cc-chaos-k6.txt 2>&1
  sleep 3
  local dup_offers dup_active created ended
  dup_offers=$(sql_platform "SELECT count(*) FROM (SELECT call_id FROM call_offers WHERE outcome='accepted' GROUP BY 1 HAVING count(*)>1) x" | tail -1)
  dup_active=$(sql_platform "SELECT count(*) FROM (SELECT assigned_agent_id FROM calls WHERE status='active' GROUP BY 1 HAVING count(*)>1) x" | tail -1)
  created=$(sql_platform "SELECT count(*) FROM calls WHERE room_name LIKE 'call-%'" | tail -1)
  ended=$(sql_platform "SELECT count(*) FROM calls WHERE room_name LIKE 'call-%' AND status='completed'" | tail -1)
  check "no call was accepted twice (duplicates: $dup_offers)" test "${dup_offers:-x}" = 0
  check "no agent holds two active calls (duplicates: $dup_active)" test "${dup_active:-x}" = 0
  check "every created call was answered and completed ($ended of $created)" test "$ended" = "$created"
  stop_api 18082
}

s_smtp_down() {
  echo "SMTP (Mailpit) is down"
  "${COMPOSE[@]}" stop mailpit >/dev/null 2>&1
  local c; c=$(code -X POST -H "X-Forwarded-For: $(ip)" -H 'Content-Type: application/json' \
    -d "{\"company_name\":\"Chaos $RANDOM\",\"full_name\":\"Chaos Tester\",\"email\":\"chaos$RANDOM@example.com\",\"password\":\"correct-horse-battery-9\"}" "$API_A/v1/auth/signup")
  check "sign-up still completes (got $c)" bash -c "[[ $c == 2* ]]"
  "${COMPOSE[@]}" start mailpit >/dev/null 2>&1
}

ALL=(postgres_restart livekit_down minio_down redis_down egress_down api_killed two_instances smtp_down)
SELECTED=("${@:-${ALL[@]}}")

echo "building API"; (cd "$ROOT/backend" && go build -o "$BIN" ./cmd/api) || exit 1
stop_api 18081; stop_api 18082; start_api 18081 19091
wait_for 30 ready_is 200 || { echo "API did not become ready; is the dev stack up and the load database seeded?"; exit 1; }
for s in "${SELECTED[@]}"; do echo; "s_$s"; done

echo; echo "passed: $pass  failed: $fail"
[[ $fail -eq 0 ]]
