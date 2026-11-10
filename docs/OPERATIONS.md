# Operations

How to run, watch, back up and upgrade CallCenter. Written for the portable reference stack in
`deploy/prod/`; the commands that matter are the same on any host. Design background:
[M6-DESIGN.md](M6-DESIGN.md).

## 1. Processes and ports

| Process | Port | Reachable from | Notes |
|---|---|---|---|
| API (`cmd/api`) | `HTTP_ADDR` (8080) | web server and reverse proxy only | Browsers never call it directly. |
| API metrics | `METRICS_ADDR` (e.g. `:9091`) | monitoring network only | Off when empty. Never publish it. |
| Web (Next.js standalone) | 3000 | reverse proxy | |
| LiveKit | 7880 + UDP media | internet (`MEDIA_DOMAIN`) | |
| Postgres, MinIO/S3, Redis (LiveKit only) | | private network | |

## 2. Probes

| Endpoint | Meaning | Use for |
|---|---|---|
| `GET /healthz` | The process is up. Never touches dependencies. | Liveness / restart decisions. |
| `GET /readyz` | Database reachable **and** schema version is at least the version this binary expects (a schema that is ahead is fine, so instances still on the previous release keep serving during a rolling upgrade). Media server and object storage are reported as `degraded`, not failed. | Load balancer readiness; deploy gating. |

`cli healthcheck <url>` does the same check from inside the distroless image (no shell, no curl).

A failing `/readyz` takes the instance out of rotation without restarting it. A new binary started
before its migration has run stays unready (`schema: "behind"`) until the migration is applied.

## 3. Metrics

Served as Prometheus text on `METRICS_ADDR` at `/metrics`. Label values are bounded (route
patterns and fixed enums, never ids or user input).

| Metric | Type | Labels | Read it as |
|---|---|---|---|
| `callcenter_http_requests_total` | counter | route, method, class | Traffic and error ratio per route (class 2xx, 3xx, 4xx, 429, 5xx). Unknown paths share `route="unmatched"`. Throttling by limiters that run inside handlers (call creation, sign-in, chat, callbacks) shows up here as class `429`; `rate_limit_rejections_total` names only the limiters that run as middleware. |
| `callcenter_http_request_duration_seconds` | histogram | route | Latency. Event streams (`…/events`) are excluded. |
| `callcenter_calls_created_total` | counter | | Calls started from widgets. |
| `callcenter_calls_ended_total` | counter | reason | How calls end (hang up, missed after max wait, failed, …). |
| `callcenter_calls_live` | gauge | status (queued, ringing, active) | `queued` is the queue depth. Read from the database at most every 5 s per scrape. |
| `callcenter_offers_total` | counter | outcome | offered, accepted, declined, timeout, cancelled, requeued. |
| `callcenter_dispatch_pass_duration_seconds` | histogram | | One routing pass for one tenant. |
| `callcenter_routing_last_sweep_timestamp_seconds` | gauge | | Time of the last finished routing sweep. Stale means routing is stuck. |
| `callcenter_recordings_total` | counter | result | started, start_failed, ready, failed, failed_stale. |
| `callcenter_recording_bytes_total` | counter | | Bytes of finished recordings. |
| `callcenter_billing_webhook_events_total` | counter | provider, type, result | ok, duplicate, invalid, error. |
| `callcenter_billing_period_closes_total`, `…_overage_charges_total{result}`, `…_fallbacks_to_free_total` | counter | | Billing sweeper outcomes. |
| `callcenter_rate_limit_rejections_total` | counter | limiter | 429s by limiter. |
| `callcenter_notify_listener_reconnects_total` | counter | | Reconnects of the LISTEN connection behind live updates. |
| `callcenter_background_errors_total` | counter | job | Failures in background jobs. |
| `callcenter_db_pool_*` | gauge | | Acquired / idle / max connections, empty acquires, total wait. |
| `go_*`, `process_*` | | | Runtime and process metrics. |

Not measured: queue wait time and answer time as histograms. Both can be derived from the
`calls` table (`queued_at`, `answered_at`); add a histogram only if a dashboard needs it live.

### Access log

One JSON line per request in production: `request_id`, `method`, `path` (no query string),
`route`, `status`, `duration_ms`, plus `tenant_id`, `user_id` and `role` for authenticated
requests and `provider`, `event_id`, `event_type` for billing webhooks. Authorization headers,
cookies, bodies and query strings are never logged (covered by `httpx` tests).
Send the `request_id` from a user report to find the exact line.

## 4. Alerts

Prometheus rule examples. Thresholds are starting points; tune them after a week of real traffic.

```yaml
groups:
  - name: callcenter
    rules:
      - alert: ApiNotReady
        expr: probe_success{job="callcenter-readyz"} == 0
        for: 2m
        labels: {severity: page}
      - alert: HighServerErrorRatio
        expr: sum(rate(callcenter_http_requests_total{class="5xx"}[5m])) / sum(rate(callcenter_http_requests_total[5m])) > 0.02
        for: 5m
        labels: {severity: page}
      - alert: RoutingStuck
        expr: time() - callcenter_routing_last_sweep_timestamp_seconds > 60
        for: 2m
        labels: {severity: page}
      - alert: CallsQueuedTooLong
        expr: callcenter_calls_live{status="queued"} > 0 and sum(rate(callcenter_offers_total{outcome="offered"}[5m])) == 0
        for: 3m
        labels: {severity: page}
      - alert: RecordingsFailing
        expr: sum(increase(callcenter_recordings_total{result=~"start_failed|failed|failed_stale"}[15m])) > 3
        labels: {severity: ticket}
      - alert: DbPoolSaturated
        expr: callcenter_db_pool_acquired_connections / callcenter_db_pool_max_connections > 0.9
        for: 5m
        labels: {severity: ticket}
      - alert: BillingWebhookErrors
        expr: sum(increase(callcenter_billing_webhook_events_total{result="error"}[15m])) > 0
        labels: {severity: ticket}
      - alert: ListenerFlapping
        expr: increase(callcenter_notify_listener_reconnects_total[10m]) > 3
        labels: {severity: ticket}
      - alert: BackgroundJobErrors
        expr: sum by (job) (increase(callcenter_background_errors_total[30m])) > 0
        labels: {severity: ticket}
```

## 5. Runbook

**Calls stay queued with agents available.** Check `RoutingStuck`. In the API log look for
`routing sweep` / `routing dispatch` errors. A pass that fails rolls back and retries on the next
sweep (every few seconds), so a persistent error is almost always the database: look at
`callcenter_db_pool_*` and `pg_stat_activity` for locks. Restarting an instance is safe.

**Agents' consoles do not update live.** Live updates travel over Postgres LISTEN/NOTIFY. Look at
`ListenerFlapping`. If the database was restarted the listener reconnects by itself; hints sent while
it was down are lost by design and the consoles re-read state on reconnect.

**Recordings fail.** `start_failed` means LiveKit Egress rejected the request (Egress down or
cannot reach the bucket); the call itself is unaffected. `failed_stale` means no result ever
arrived (Egress crashed mid-call). Check Egress logs and `STORAGE_EGRESS_ENDPOINT`: it is the address
*Egress* uses, not the API or the browser. Recording starts when an agent accepts and takes 5–8 s
to begin, so the first seconds of a call are not recorded (known; see M4 design).

**Billing webhook errors.** The provider retries failed deliveries, and processing is idempotent by
event id, so errors are safe to retry. Find the line by `event_id` in the access log. A signature
failure (`result="invalid"`) means a wrong webhook secret or someone probing the endpoint.

**Many 429s.** `callcenter_rate_limit_rejections_total` names the limiter. The in-process limiters are per
instance, so with N instances the effective limit is N times the configured one; apply the edge limits
in `deploy/prod/Caddyfile` or your proxy for a hard ceiling. Calls refused for capacity return
"busy": raise `LIMIT_LIVE_CALLS_PER_TENANT` / `LIMIT_LIVE_CALLS_TOTAL` only after checking LiveKit capacity.

**Database pool saturated.** Raise `DB_MAX_CONNS` only if Postgres has headroom
(`max_connections` minus other clients); each API instance holds up to that many. Statement,
lock and idle-in-transaction timeouts are set on every connection so one stuck query cannot hold
the pool.

## 6. Scheduled maintenance

Run both from a scheduler (cron, a systemd timer, the host's job runner) with the **owner**
database role in `MIGRATIONS_DATABASE_URL`. Both report first and change nothing without a flag.

```bash
# Daily: expired sessions and tokens (kept 7 days after expiry), raw webhook payloads older than 90 days.
cli maintenance            # dry run: prints counts, changes nothing
cli maintenance -apply

# Weekly: recordings in the bucket whose tenant no longer exists.
cli storage-reconcile          # report only
cli storage-reconcile -delete  # removes orphaned tenants' objects
```

- `maintenance` runs in one transaction; the dry run executes the same statements and rolls back,
  so its counts are exactly what `-apply` will do. Webhook event ids are kept forever; only the
  payload is cleared. Calls, recordings rows and audit entries are never touched.
- `storage-reconcile` only ever considers keys shaped `tenants/<uuid>/…`. Anything else (for
  example the `EG_*.json` manifests LiveKit Egress writes beside recordings) is listed as
  *unrecognised* and never deleted. `-delete` refuses to run when the tenants table is empty,
  which would mean the wrong database.
- Recording retention is a product decision and is not implemented; storage grows until a tenant
  deletes recordings or an operator reconciles.

## 7. Backups and restore

Backups belong to the host: Postgres base backups with WAL archiving (or volume snapshots taken
with `pg_backup_start`), and versioning on the recordings bucket. The application adds nothing the
database does not already hold except the recordings objects.

What must be restorable: the Postgres database (all tenants, users, calls, billing) and the
recordings bucket. Redis holds nothing durable.

**Restore drill** (run it after any change to backups, and at least quarterly):

```bash
deploy/scripts/restore-drill.sh
```

It dumps the database, restores it into a scratch database, compares the row count of every table,
checks the migration version matches, then drops the scratch database. The source is only read.
On other hosts set `PG_CONTAINER`, `PG_USER` and `SOURCE_DB`. For a real recovery:

1. Restore the base backup and replay WAL to the target time into a **new** instance.
2. Point `MIGRATIONS_DATABASE_URL` at it and run `cli migrate status`. The version must be the
   one the deployed API expects (`/readyz` checks the same).
3. Create the runtime role grants (`deploy/postgres/roles.sql`) if the restore did not carry them.
4. Start one API instance, check `/readyz`, then sign in as a tenant admin and open a recording.
5. Run `cli storage-reconcile` (report only) to see whether the bucket and database agree.

Sessions restored from a backup may include revoked ones that were still valid at backup time;
force a global sign-out by deleting rows from `sessions` if the backup is older than an incident.

## 8. Upgrades

Order: **migrate → API → web**. The `migrate` service in `deploy/prod/docker-compose.yml` runs
`cli migrate up` once and the API waits for it.

1. Take a database backup (or confirm the last one) before a release with migrations.
2. Pull the new images; run the migrate job. Rule for every migration: it must stay compatible with the previous
   API release (add columns and tables before code uses them; drop only in a later release), because old instances
   keep serving while the new ones start. This is a convention reviewers must enforce; nothing checks it.
3. Roll the API one instance at a time. An instance receiving SIGTERM stops accepting work,
   closes event streams (browsers reconnect to another instance), finishes in-flight requests and
   waits for background tasks (such as starting a recording) up to `SHUTDOWN_TIMEOUT`.
   A new instance stays unready until the schema is at least its own version.
4. Roll the web server after the API.

**Rollback.** Migrations are forward-only in production: `Down` sections exist for development.
Roll back by redeploying the previous API/web images; the schema is compatible by rule 2. If a
release must be reverted *including* its schema, restore from backup (section 7), accepting data loss
since the backup.

## 9. Capacity knobs

| Variable | Default | Effect |
|---|---|---|
| `DB_MAX_CONNS` | 20 | Pool size per API instance. |
| `LIMIT_LIVE_CALLS_PER_TENANT` | 50 | Live calls (queued + ringing + active) one tenant may have; further callers hear "busy". |
| `LIMIT_LIVE_CALLS_TOTAL` | 0 (off) | Same, across all tenants. Set it from LiveKit capacity. |
| `SHUTDOWN_TIMEOUT` | see config | Time allowed to drain on SIGTERM. |
| `TRUSTED_PROXIES` | | Peers allowed to set `X-Forwarded-For`. Required in production. |

## 10. Query review

Method: `loadtest/seed.sql` (one tenant with 100,000 calls, 85,000 recordings, 100 agents; 20 small
tenants), then `loadtest/explain.sql` as the runtime role, so row-level security applies as in
production. Postgres 18 in Docker on the machine described in section 11, after `VACUUM ANALYZE`.
Times are single executions; repeated runs varied by up to 2× for the slower queries.

| Query | Result | Finding |
|---|---|---|
| Call history, first page | **717 ms → under 1 ms** | See below: the row-level security policy cannot use an index. |
| Call history, page 2,001 (offset 50,000) | 135–173 ms → 58–90 ms | Same cause; deep offsets still read the skipped rows. |
| Call history, status + department filter | 12 ms → 0.3 ms | Same cause. |
| Call history, total count | 73–151 ms | Index-only scan over every call of the tenant: grows linearly. |
| Usage: call seconds in the period | 30–56 ms | Index scan over the period's 28,000 answered calls. |
| Usage: storage bytes | 64–79 ms | Index-only scan over all 85,000 recordings of the tenant (the index already exists). |
| Pick an agent / queued calls / live-call cap / live calls by status | 0.04–0.5 ms | Partial indexes on live statuses already serve these. |

**Finding: row-level security alone cannot use an index.** The policy is
`app_is_platform() OR tenant_id = app_tenant_id()`; the planner cannot turn an `OR` with a function
into an index condition, so a query that relies on the policy for its tenant filter scans and sorts
the whole table. Stating `tenant_id = $n` in the query as well makes the same plan use
`calls_tenant_queued_idx`. The call history list now does this (`history/repository.go`). The other
hot queries already state the tenant. **Rule for new list queries on large tables: state `tenant_id`
explicitly; the policy is the safety net, not the access path.**

No index was added: with the explicit predicate every measured path uses an existing index, and an
extra `(tenant_id, department_id, queued_at)` index on calls bought nothing measurable at this volume.

**Known limits, not fixed:** the history total and the two usage sums read every row they count, so
they cost roughly 0.1–0.15 s each for a tenant with 100,000 calls or 85,000 recordings. Usage checks
are throttled (section 11) so this is not paid per call. The proper fix when a tenant needs it is a
rolled-up counter table maintained by the events that change it; that is a design change and was not
made without a measured need.

## 11. Load tests

Scripts: `loadtest/` (see its README). **Machine:** Intel Core i9-9880H (8 cores, 16 threads),
16 GB RAM, macOS, Docker Desktop. Postgres, LiveKit, Egress, MinIO, Redis and Mailpit ran in
containers on the same machine as the API and as k6, so every number below includes the load generator
competing for the same CPU. They are useful for comparing before and after and for finding
bottlenecks. They are **not** capacity numbers for production hardware. LiveKit media capacity was
not measured at all (callers never joined the room).

| Scenario | Load | Result |
|---|---|---|
| `widget_config` | 200 requests/s for 30 s | p95 29 ms, 0 errors (target p95 < 200 ms: met) |
| `call_flow` | 5 calls/s for 30 s, 50 agents; time from creating a call to it ringing an agent | **p95 about 0.3 s** in three consecutive runs (302, 306, 307 ms; the callers poll every 250 ms, which is included). Before the fixes below: p95 12–35 s. (target p95 < 1 s: met) |
| `status_polling` | 2,000 callers polling every 3 s (about 667 requests/s wanted) | 553 requests/s achieved, **p95 1.9 s** with `DB_MAX_CONNS=20`, 1.25 s with 50, 0 errors (target p95 < 200 ms: **not met** on this machine) |
| `webhook_burst` | 60 signed webhooks/s for 20 s, each delivered three times | 1,201 deliveries: 401 stored, 800 acknowledged as duplicates, 0 errors, p95 6 ms |

In `status_polling` all 2,000 calls waited in one department's queue, which is far deeper than a real
queue; each poll counts its position (about 2 ms at depth 1,500). A real deployment would see far
shorter queues, but the result stands as the worst case measured. Raising the pool helped, which points
at connection contention rather than slow queries; with a dedicated database host this scenario should
be re-run before trusting any number.

**Three bottlenecks the load tests found and fixed** (each was invisible in the unit and integration tests):

1. **Tenant lock blocked inserts.** `LockTenant` used `FOR UPDATE` on the tenant row, which conflicts
   with the `FOR KEY SHARE` every insert into a child table takes for its foreign key. A routing pass
   or call creation therefore blocked every concurrent insert of calls, offers and recordings of that
   tenant. It is now `FOR NO KEY UPDATE`: still exclusive between lock holders, still blocks deleting
   the tenant, no longer blocks inserts.
2. **Usage checks ran twice per call at about 150 ms each** (call ended, recording started) and used
   most of the database CPU. They are now throttled to once per 10 s per tenant, with one trailing run
   so the last event of a burst still produces its notice (`billing/throttle.go`).
3. **History list scanned the whole tenant** (section 10).

After 1 and 2 the total time requests spent waiting for a database connection during a `call_flow` run fell from 1,100–2,700 s to 40 s.
A single run in which `call_flow` took 2.45 s at p95 coincided with the recorder starting about 150
recordings at once; Egress cannot keep up on a laptop (many recordings fail to start there), which
is the expected failure mode described in section 12.

## 12. Failure tests

`chaos/run.sh` (see its README) runs each scenario against the dev stack and asserts the outcome.
Last full run: **31 of 31 checks passed.**

| Failure | Observed |
|---|---|
| Postgres stopped and started | `/healthz` stays 200; `/readyz` 503; a caller creating a call gets HTTP 500; readiness and call creation recover on their own. |
| LiveKit stopped | Call creation answers **503 `media_unavailable`**; no call left queued; the call is marked failed with that reason; `/readyz` stays 200 with `degraded: ["media"]`; calls work again after LiveKit returns. |
| MinIO stopped | `/readyz` 200 with `degraded: ["storage"]`; calls still start. |
| Redis stopped | API stays ready; after Redis and LiveKit return, calls work. |
| Egress stopped | The agent accepts, the call is active, the recording ends `failed`, the call ends normally. |
| API killed with `kill -9` | An answered call stays active in the database and can be ended after the restart; a call that was waiting is offered to the agent after the restart. |
| Two API instances, callers on one and agents on the other | 151 calls: none accepted twice, no agent on two calls, all completed. |
| SMTP stopped | Sign-up still completes. |

Bugs the failure tests found, now fixed (each has a regression test):

- **`/readyz` reported the database as down whenever storage or media was down.** The optional
  dependencies were probed one after another with the same 2 s deadline as the database check, so a
  hanging dependency used up the database's time. They are now probed in parallel with their own
  deadlines.
- **A media outage surfaced as HTTP 500 `internal_error`.** It is now 503 `media_unavailable` with a
  message a caller can read.

Not fixed: when Postgres is down, API requests answer 500 `internal_error`, not 503. Clients cannot tell
an outage from a bug without the logs. Mapping database connection errors to 503 is a small change
worth making when the first operator asks for it.

**Not tested:** a payment provider outage (needs provider sandboxes); the NOTIFY fan-out to event streams
on two instances (the two-instance test checks routing correctness, not stream delivery); behaviour
behind the production proxy (Caddy) and TLS; multi-node LiveKit.
