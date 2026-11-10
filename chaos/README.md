# Failure tests

`chaos/run.sh` stops, kills or restarts parts of the local dev stack and asserts what the API does.
It needs the dev stack (`make up`) and the seeded load database (see
[loadtest/README.md](../loadtest/README.md)); it starts its own API instances on ports 18081 and
18082 and changes only the load database. Stopped services are restored on exit.

```bash
chaos/run.sh                       # every scenario (about 6 minutes)
chaos/run.sh livekit_down minio_down   # selected scenarios
```

| Scenario | Asserts |
|---|---|
| `postgres_restart` | `/healthz` stays up, `/readyz` fails, callers get a 5xx instead of hanging, readiness and call creation recover without restarting the API |
| `livekit_down` | call creation answers 503 `media_unavailable`, no call is left queued, the call is marked failed, `/readyz` stays 200 and lists `media` as degraded, calls work again afterwards |
| `minio_down` | `/readyz` stays 200 and lists `storage` as degraded, calls still start |
| `redis_down` | the API stays ready and live, calls work again once Redis and LiveKit are back |
| `egress_down` | an agent can still accept, the call is active, the recording is marked `failed`, the call ends normally |
| `api_killed` | after `kill -9` the answered call is still active and can be ended, a call that was waiting is offered after the restart |
| `two_instances` | callers on one instance and agents on another: no call accepted twice, no agent on two calls, every call completed |
| `smtp_down` | sign-up still completes |

Not covered: a payment provider outage (needs live provider sandboxes).
