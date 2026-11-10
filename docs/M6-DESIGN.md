# M6 — Hardening (design, v0.1)

Status: **draft for review, nothing implemented.** Builds on `ARCHITECTURE.md` v0.7 and the M1–M5 code.
Labels: **Decision** (already confirmed), **Proposal** (my recommendation), **Assumption**, **Open question**.

**Goal (from §14):** ready for staging. Concretely: it can be built into images and deployed from the repository, it refuses to start with development secrets, abusive traffic is bounded, operators can see what is happening, and failures and load have been exercised, not assumed.

**Not in M6:** Kubernetes manifests, autoscaling, multi-region, compliance paperwork (SOC 2, GDPR processes), a third-party penetration test (recommended before real customers; I cannot do one), recording retention policies (a product decision).

---

## 1. What an audit of the current code found

These are facts from the repository today, and they decide the scope below.

| Area | Today | Gap |
|------|-------|-----|
| Build and deploy | `deploy/docker-compose.yml` is **dev only**. No Dockerfiles, no production configuration, no CI. | Nothing can be shipped from the repo. |
| Secrets | Dev keys live in `livekit.yaml`, `egress.yaml`, `docker-compose.yml`, `.env.example`. The API does not check them. | A production start with a dev key would run silently. |
| Rate limiting | Auth, call creation, chat and callbacks each have an **in-process** limiter. Not limited: `GET /v1/public/widgets/{key}` (a DB read plus limit queries per hit), the 3-second call-status poll, every authenticated endpoint, recording access, all webhooks. | Limits reset on restart and multiply with each API instance; several public paths are unbounded. |
| Observability | `slog` request logs with a request id. `GET /healthz` pings Postgres. | No metrics, no readiness check for dependencies, no tracing, no alerts to base on. |
| Database | `pgxpool` with defaults, no statement or lock timeouts, a dedicated LISTEN connection on top. | A slow query or a stuck lock can hold requests and the per-tenant dispatch lock indefinitely. |
| Shutdown | `Server.Shutdown` waits 15 s. Event streams (SSE) end only when the client leaves. Background goroutines (recording start, usage checks) are not tracked. | Deploys can hang on open streams and drop in-flight work. |
| Web security headers | Only the widget page sends `frame-ancestors`. App pages can be framed by any site. | Clickjacking is possible on the admin and agent consoles. |
| Capacity | `maxLiveCallsPerTenant = 50` is a constant. No global cap. | Not tunable; no protection against one noisy tenant exhausting the media server. |
| Data lifecycle | Expired sessions, used tokens and old webhook payloads are never removed. Storage objects of a deleted tenant stay (M4 note). | Unbounded growth and orphaned recordings. |
| Verification | Unit and integration tests, API smoke scripts. No load test, no failure test, no query-plan review. | Behaviour under load and under outages is unknown. |

---

## 2. Workstreams

| # | Workstream | Outcome |
|---|------------|---------|
| A | **Production readiness** | Dockerfiles, a reference production stack, CI, config guards, graceful shutdown, readiness probe, web security headers |
| B | **Observability** | Metrics, a readiness endpoint, useful log fields, alert rules and a runbook |
| C | **Abuse protection and capacity** | Rate limits on every public path, configurable caps, DB timeouts and pool sizing |
| D | **Verification** | Load tests, failure ("chaos") tests, query-plan review, results written down with their limits |
| E | **Operations** | Maintenance job, storage reconciliation, backups and restore procedure, upgrade procedure |

---

## 3. A — Production readiness

### 3.1 Config guards (fail fast)
In `APP_ENV=production` the API **refuses to start** when any of these hold, and says which:
- a known development value is in use (`devkey`, the `devsecret…` secret, `callcenter-dev-secret`, `fake-billing-dev-secret`, the dev database passwords);
- `BILLING_FAKE` is on (already refused), `TRUSTED_PROXIES` is the loopback default, or `WEB_BASE_URL` / `LIVEKIT_PUBLIC_URL` are not `https` / `wss`;
- the database URL uses the owner role (the runtime role must not own tables);
- SMTP is not configured.
A small `config.ValidateProduction()` holds the rules and is unit-tested.

### 3.2 Images
- `backend/Dockerfile` (multi-stage; static binaries `api` and `cli`; non-root; read-only root filesystem friendly) and `web/Dockerfile` (Next.js standalone output; non-root).
- One image per service, no secrets baked in, configuration only through environment variables, `HEALTHCHECK` on the readiness endpoint.

### 3.3 Reference production stack (`deploy/prod/`)
Hosting is still undecided (D15), so M6 ships a **portable reference**, not a cloud template:
- `docker-compose.yml` with `api`, `web`, one-shot `migrate`, `livekit`, `egress`, `redis`, and a reverse proxy; Postgres and object storage are **external** (any Postgres 16+ and S3-compatible store), with optional bundled versions behind a compose profile for small installs.
- **Caddy** as the reverse proxy: automatic TLS, SSE-safe (no response buffering), forwards `X-Forwarded-For` only from itself so the API's `TRUSTED_PROXIES` rule holds.
- `livekit.prod.yaml` and `egress.prod.yaml` templates: keys from environment, `use_external_ip`, TURN over TLS on 443, the webhook URL, and Redis. **I cannot test LiveKit with a public IP or real TURN from here**, so this file is reviewed against LiveKit's documentation but marked unverified until it runs on a real host.
- `postgres/roles.sql`: creates the runtime role with a password supplied at run time (no baked password) and the grants the migrations expect.
- `.env.production.example` documenting every variable, with the guard rules of §3.1 beside them.

### 3.3 CI (GitHub Actions)
`.github/workflows/ci.yml`: Go `vet` and tests against a Postgres service container (with the migrate/rollback/migrate check), `govulncheck`; web `typecheck`, `lint`, `build`, `npm audit` (failing on high severity); a Docker build of both images. **I cannot run GitHub Actions here**; the same commands run locally and the workflow stays "unverified until its first run" in the notes.

### 3.4 Shutdown, readiness, headers
- **Graceful shutdown:** a base context cancelled when shutdown starts ends every event stream (browsers reconnect to another instance); background goroutines register with a `sync.WaitGroup` and are awaited within the shutdown budget; the sweepers already stop on context.
- **`GET /readyz`** (new) returns 200 only when the database answers and migrations are at the expected version; storage, LiveKit and Redis report as **degraded** (a JSON field), not as not-ready, because calls without recording are still better than a dead service. `GET /healthz` stays as the cheap liveness check.
- **Web headers** for every page except the widget: `Content-Security-Policy: frame-ancestors 'none'`, `X-Content-Type-Options`, `Referrer-Policy`, `Permissions-Policy` (microphone only where needed: `/agent`, and the widget page for its embedder), and HSTS in production.
- **Strict CSP:** a nonce-based `script-src` with `connect-src` for the API origin, the LiveKit `wss` URL and the storage origin (presigned media). **Proposal:** ship it in **report-only** first, review reports on staging, then enforce (open question 4).

---

## 4. B — Observability

- **Metrics** at `/metrics` on a **separate internal listener** (`METRICS_ADDR`, off by default), in Prometheus format via `prometheus/client_golang` (open question 1):
  - HTTP: requests, errors and latency by route pattern and status class (never raw paths or ids).
  - Calls: created, by outcome (`active`, `missed`, `abandoned`, `failed`); time from creation to offer; time from offer to accept; queue depth; live calls.
  - Routing: offers by outcome, dispatch pass duration, sweeper lag.
  - Recording: started, ready, failed, startup time, bytes.
  - Billing: webhook events by type and result, period closes, overage charges, fallbacks to free.
  - Platform: DB pool in use and wait time, NOTIFY listener reconnects, rate-limit rejections by limiter, background job errors.
- **Logs:** keep JSON in production; every line carries `request_id`, and authenticated requests add `tenant_id` and `user_id`; webhooks log the provider event id. No secrets, tokens, card or caller data (a unit test asserts the redaction of the fields we know about).
- **Alerts and runbook** (`docs/OPERATIONS.md`): suggested alert rules (API error rate, p95 latency, calls `failed` rate, recordings `failed` rate, queue wait over the tenant maximum, DB pool exhausted, webhook processing errors, period-close failures) each with "what it means" and "what to do".
- **Tracing is out of scope** (a single process with one database makes metrics and logs enough for now).

---

## 5. C — Abuse protection and capacity

### 5.1 Rate limiting
- **A global per-IP limiter** in front of everything (generous: it exists to stop floods, not to shape normal use) plus tighter named limits on the paths that are cheap to abuse:

| Path | Limit (proposal) |
|------|------------------|
| `GET /v1/public/widgets/{key}` | 120 / min / IP; the config response is also cached for 5 s per key (it runs several queries) |
| `GET /v1/public/calls/{id}` (status poll) | 60 / min / call |
| recording access, callback claim, login (existing) | existing limits kept; recording access 30 / min / user |
| webhooks | 600 / min / IP, plus the existing signature check and body cap |
| authenticated API | 600 / min / user |

- **Multi-instance behaviour (open question 2):** limiters stay **in process**, so the effective limit is *N* instances × the limit. The reference stack puts Caddy in front, and the guidance is to also configure edge rate limiting there. A shared (Postgres or Redis) limiter would add a query to every request or a new dependency to the API (D26/D28 keep Redis out of it), so I propose not doing it unless measurements show abuse getting through.
- Rejections are counted in metrics, answered `429` with `Retry-After`.

### 5.2 Capacity
- `maxLiveCallsPerTenant` becomes `LIMIT_LIVE_CALLS_PER_TENANT` (default 50) and a new `LIMIT_LIVE_CALLS_TOTAL` (default unset = unlimited) protects the media server. Refusals use the existing `busy` response.
- Page size, body size and SSE-per-user caps stay as they are and are documented.

### 5.3 Database
- Explicit pool size (`DB_MAX_CONNS`, default 20), `statement_timeout` 15 s, `lock_timeout` 5 s and `idle_in_transaction_session_timeout` 30 s on the runtime connections. The dispatcher's tenant lock therefore cannot be held longer than its statement budget.
- Outbound calls (LiveKit, storage, providers, SMTP) all get explicit timeouts (a review item, mostly adding the missing ones to the media adapter) so a slow dependency cannot hold a request goroutine.
- The slow-query review of §6.3 may add indexes in one new migration.

---

## 6. D — Verification

### 6.1 Load tests (`loadtest/`, k6 scripts run from a container)
Scenarios, each with a stated target and an honest note of the machine it ran on:

| Scenario | What it shows |
|----------|---------------|
| Widget config reads | Throughput and p95 of the public path, with and without the new cache |
| Call creation to offer | Time from `POST …/calls` to an offer on an agent's session with 100 simulated agents (API only; no media) |
| Status polling | 2,000 callers polling every 3 s |
| Event streams | 1,000 SSE connections and the time for a hint to reach them |
| Chat | Message rate against the per-call limit |
| Billing webhook burst | Idempotency and latency under replays |

A seeding command (`cli seed-load`) creates tenants, agents and history so list pages and the board are measured with real volumes (100k calls). **Media (LiveKit) capacity is not measurable on a laptop**; the plan records LiveKit's own `lk load-test` as the tool for sizing a real host and does not claim numbers I cannot produce.
**Proposal for targets** (to be replaced by measured values): p95 API latency under 200 ms at 200 req/s; offer within 1 s of call creation at p95 with agents available; no errors from limits below their configured ceilings.

### 6.2 Failure tests (`chaos/`, scripted with `docker compose stop/start`)
Each scenario states the expected behaviour and the script asserts it through the API:

| Failure | Expected |
|---------|----------|
| Postgres restarts | API errors cleanly, `/readyz` fails, recovers by itself, no corrupted call states, sweepers heal |
| LiveKit down | Call creation answers `media_unavailable` (call marked `failed`); no stuck `queued` rows |
| Egress down or slow | Recording `failed` with a reason; the call is unaffected |
| MinIO down | Playback refused with a clear error; recordings fail, calls continue |
| Redis down | LiveKit/Egress affected only; the API stays ready |
| SMTP down | Emails logged as failures; sign-up and billing still complete |
| Payment provider outage | Checkout answers `provider_unavailable`; webhooks are retried by the provider |
| API killed mid-call | Calls survive (media is separate); on restart the sweepers re-offer, finish or miss them |
| Two API instances | Dispatch never double-offers or double-accepts (re-uses the M3 race tests under a running pair); NOTIFY reaches streams on both |

### 6.3 Query review
`EXPLAIN (ANALYZE, BUFFERS)` on the hot paths with the seeded volume: dispatch (`PickAgent`, queued calls), call history list and filters, the live board, usage sums (minutes and storage, which run on every widget load), callback lists, recording lookups. Findings and any new indexes go into `00009_hardening.sql`.

---

## 7. E — Operations

- **`cli maintenance`** (run on a schedule by cron or the host's scheduler, with the owner database role): deletes expired and revoked sessions, used or expired user tokens, billing webhook payloads older than 90 days (keeping the event id for idempotency), and callers' temporary data past its token expiry that is not needed (call rows are history and stay). Dry-run by default (`-apply` to change data); every run logs counts.
- **`cli storage-reconcile`**: lists objects under `tenants/<id>/…` whose tenant no longer exists. **Reports by default; deleting needs `-delete`** because an orphan check that is wrong is destructive. This closes the M4 note about deleted tenants' recordings.
- **Backups and restore:** Postgres base backups plus WAL archiving or the host's snapshots, object storage versioning, and a **tested restore procedure** in the runbook (restore into a scratch database, run `migrate status`, run the smoke script). I can write and run the restore drill against the dev stack; production backup tooling belongs to the host.
- **Upgrades:** documented order (migrate job, API, web), rollback rules (migrations are forward-only in production; each migration's `Down` is for development), and how to drain an API instance (the readiness probe plus graceful shutdown).
- `docs/OPERATIONS.md` ties §3–§7 together: configuration reference, alert rules, procedures, and the known limits (recording start delay, in-process limiters, unverified live providers).

---

## 8. Changes to earlier decisions (need your OK)

| # | Earlier text | M6 proposes | Why |
|---|--------------|-------------|-----|
| C1 | D26/D28: the API does not use Redis | Unchanged: rate limits stay in process | Avoids a hot-path dependency; edge limiting covers multi-instance |
| C2 | Dependencies kept minimal (CLAUDE.md) | Add `prometheus/client_golang` | The de-facto standard; hand-rolling the exposition format and histograms adds bug surface (open question 1) |
| C3 | `/healthz` only | Add `/readyz` (and keep `/healthz`) | Deploys and load balancers need to know when to send traffic |
| C4 | Constants for live-call caps | Configuration | Operators must tune capacity |
| C5 | Hosting undecided (D15) | Portable Docker reference stack, no cloud-specific templates | Keeps D15 intact |

## 9. Assumptions

1. A single region and a single Postgres primary; read replicas and sharding are out of scope.
2. Caddy is an acceptable reverse proxy for the reference stack; any proxy that follows the same header and buffering rules works.
3. LiveKit and Egress run as in the reference stack (one SFU node, one recorder node); scaling them out is operational work described, not automated.
4. CI is GitHub Actions because the repository is on GitHub.
5. Targets in §6.1 are proposals to be replaced by measured values; results are reported with the hardware they were measured on.

## 10. Open questions

1. **C2 — Add `prometheus/client_golang`?** Recommended: yes.
2. **C1 — Keep rate limiters in process and rely on edge limiting across instances?** Recommended: yes; revisit only if abuse gets through.
3. **Strict nonce-based CSP:** ship in report-only first and enforce after staging review (recommended), or enforce immediately, or skip strict CSP and keep only the baseline headers?
4. **Should M6 also change recording to start when the call rings** (M4's known 5–8 s loss of the opening)? Recommended: **only if you want it now**; it changes the "ringing time is never recorded" rule and adds recorder cost, so I would keep it out of M6 unless you say otherwise.

## 11. Implementation order

1. **A:** config guards and tests; graceful shutdown; `/readyz`; web headers (CSP report-only); Dockerfiles; CI workflow; `deploy/prod` stack and templates. Build both images locally to prove they build and start.
2. **C:** database timeouts and pool; configurable caps; rate limits with metrics hooks.
3. **B:** metrics, log fields, `docs/OPERATIONS.md` alert rules.
4. **E:** `cli maintenance`, `cli storage-reconcile`, restore drill against the dev stack.
5. **D:** `cli seed-load`, query review and `00009_hardening.sql`, load scripts and results, chaos scripts and results.
6. Final: full suite, update `ARCHITECTURE.md` (→ v0.8) and the README, list what remains unverified (live providers, LiveKit production config, GitHub Actions first run, real-microphone calls).

---

## 12. As built: differences from this design

Recorded after implementation so the design and the code do not drift apart.

| Design said | What was built | Why |
|---|---|---|
| `cli seed-load` command | `loadtest/seed.sql` and `loadtest/seed-polls.sql`, run with `psql` | Test data does not belong in the production CLI binary; plain SQL is shorter and faster to run. |
| New indexes in `00009_hardening.sql` | None; the migration only grants the runtime role read access to `goose_db_version` | The query review showed every hot path already has an index once list queries state `tenant_id` (OPERATIONS.md §10). |
| Metrics for offer and answer latency histograms | Not built | They need extra columns or queries; the times can be derived from `calls`. Dispatch pass duration and a last-sweep timestamp are exported instead. |
| Load scenarios: event streams (1,000 SSE) and chat rate | Not run | k6 cannot hold server-sent event streams, and no custom client was written. Widget config, call flow, status polling and webhook burst were run. |
| Failure test: payment provider outage | Not run | Needs provider sandboxes. |
| Targets from §6.1 | Met for widget config, call flow and webhook burst; **not met** for 2,000 status pollers on the test laptop | Reported as measured in OPERATIONS.md §11. |

Beyond the design, load and failure testing found and fixed: a tenant lock that blocked child
inserts (`FOR UPDATE` → `FOR NO KEY UPDATE`), usage checks that ran twice per call (now throttled),
a readiness probe that reported the database down when storage was down, and a media outage that
surfaced as HTTP 500 instead of 503 `media_unavailable`.
