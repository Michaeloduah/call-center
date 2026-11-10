# Load tests

Reproducible API load tests with [k6](https://k6.io) (run from a container, nothing to install)
plus a seed script and a query-plan review. Results and their limits are in
[docs/OPERATIONS.md](../docs/OPERATIONS.md) (sections 10 and 11).

**These tests exercise the API and database. Media (LiveKit) capacity is not measured**: callers
never join the room. Size a real media host with LiveKit's own `lk load-test`.

## Setup (scratch database, never a real one)

```bash
make up
docker exec callcenter-postgres-1 psql -U callcenter -d postgres -c 'CREATE DATABASE callcenter_load'
(cd backend && MIGRATIONS_DATABASE_URL='postgres://callcenter:callcenter@localhost:55432/callcenter_load?sslmode=disable' go run ./cmd/cli migrate up)
docker exec -i callcenter-postgres-1 psql -U callcenter -d callcenter_load -v ON_ERROR_STOP=1 -v big_calls=100000 < loadtest/seed.sql
docker exec callcenter-postgres-1 psql -U callcenter -d callcenter_load -c 'VACUUM ANALYZE'
```

The seed creates a tenant with 100 agents, 5 departments (open all day) and 100,000 calls with
85,000 recordings, 20 small tenants, and known test sessions (`lt-agent-1` … `lt-agent-100`).

Start an API on the scratch database. `TRUSTED_PROXIES` must cover both IPv4 and IPv6 because every
virtual user sends a random `X-Forwarded-For`; otherwise all traffic shares one IP and the per-IP
limiters correctly reject it, which would measure the limiter and not the API. The port is not 8081,
which other local services often use.

```bash
cd backend && set -a && . ./.env && set +a
HTTP_ADDR=:18081 METRICS_ADDR=:19091 TRUSTED_PROXIES='0.0.0.0/0,::/0' LIMIT_LIVE_CALLS_PER_TENANT=5000 \
DATABASE_URL='postgres://callcenter_app:callcenter_app@localhost:55432/callcenter_load?sslmode=disable' \
go run ./cmd/api
```

## Scenarios

```bash
run() { docker run --rm -i -e SCENARIO=$1 "${@:2}" grafana/k6:0.57.0 run --quiet --no-color - < loadtest/k6/scenarios.js; }

run widget_config                     # 200 requests/s of the public widget configuration
run call_flow                         # 5 calls/s answered by 50 agents: time from create to ringing
docker exec -i callcenter-postgres-1 psql -U callcenter -d callcenter_load -v ON_ERROR_STOP=1 < loadtest/seed-polls.sql
run status_polling                    # 2,000 waiting callers polling every 3 s
run webhook_burst -e FAKE_WEBHOOK_SECRET=fake-billing-dev-secret -e RUN_ID=$(date +%s)   # replays must be duplicates
```

Read the API's own view while a scenario runs: `curl localhost:19091/metrics`. Delete the calls a
scenario created before repeating it (see `chaos/run.sh`, `reset_state`).

## Query plans

```bash
docker exec -i callcenter-postgres-1 psql -U callcenter_app -d callcenter_load -f - < loadtest/explain.sql
```

Run it as the runtime role so row-level security applies, exactly as in production.

## Not covered

Event streams (1,000 SSE connections) and chat message rates: k6 cannot hold server-sent event
streams, and a purpose-built client was not written. See the unverified list in OPERATIONS.md.
