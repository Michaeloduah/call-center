// k6 load scenarios for the API (no media: callers never join the LiveKit room).
// Run one scenario at a time (see loadtest/README.md):
//   docker run --rm -i -e SCENARIO=widget_config -e BASE_URL=http://host.docker.internal:18081 grafana/k6:0.57.0 run - < loadtest/k6/scenarios.js
//
// The target API must run with TRUSTED_PROXIES covering the load generator (IPv4 and IPv6: 0.0.0.0/0,::/0), because every virtual
// user sends a random X-Forwarded-For. Without that, all traffic shares one IP and the per-IP
// limiters (correctly) reject it, which would measure the limiter and not the API.
import http from 'k6/http';
import crypto from 'k6/crypto';
import { check, sleep } from 'k6';
import { Trend, Counter } from 'k6/metrics';

const BASE = __ENV.BASE_URL || 'http://host.docker.internal:18081';
// Agents may talk to a different instance than callers (two-instance test).
const AGENT_BASE = __ENV.AGENT_BASE_URL || BASE;
const KEY = 'wk_LoadTestKey00000000001';
const FAKE_SECRET = __ENV.FAKE_WEBHOOK_SECRET || '';

const offerLatency = new Trend('call_to_ringing_ms', true);
const callsCreated = new Counter('calls_created');
const callsRefused = new Counter('calls_refused');

function randomIp() {
  return `10.${Math.floor(Math.random() * 250)}.${Math.floor(Math.random() * 250)}.${1 + Math.floor(Math.random() * 250)}`;
}
const anon = () => ({ headers: { 'X-Forwarded-For': randomIp(), 'Content-Type': 'application/json' } });
const agentHeaders = (n) => ({ headers: { Authorization: `Bearer lt-agent-${n}`, 'X-Forwarded-For': `10.200.${n}.1`, 'Content-Type': 'application/json' } });

const scenarios = {
  // Public widget configuration: the path every page view of a customer's site hits.
  widget_config: {
    scenarios: { widget_config: { executor: 'constant-arrival-rate', rate: 200, timeUnit: '1s', duration: '30s', preAllocatedVUs: 100, maxVUs: 400 } },
    thresholds: { http_req_duration: ['p(95)<200'], http_req_failed: ['rate<0.01'] },
  },
  // Callers create calls and 50 agents answer: time from POST to the call ringing an agent.
  call_flow: {
    scenarios: {
      agents: { executor: 'per-vu-iterations', vus: 50, iterations: 1, maxDuration: '70s', exec: 'agent' },
      callers: { executor: 'constant-arrival-rate', rate: 5, timeUnit: '1s', duration: '30s', preAllocatedVUs: 50, maxVUs: 200, exec: 'caller', startTime: '5s' },
    },
    thresholds: { call_to_ringing_ms: ['p(95)<1000'], calls_refused: ['count==0'] },
  },
  // 2,000 queued calls (loadtest/seed-polls.sql) polled every 3 s, as waiting callers do.
  status_polling: {
    scenarios: { status_polling: { executor: 'constant-vus', vus: 2000, duration: '60s' } },
    thresholds: { http_req_duration: ['p(95)<200'], http_req_failed: ['rate<0.01'] },
  },
  // Signed billing webhooks, each delivered three times: replays must be acknowledged, not applied.
  webhook_burst: {
    scenarios: { webhook_burst: { executor: 'constant-arrival-rate', rate: 60, timeUnit: '1s', duration: '20s', preAllocatedVUs: 50, maxVUs: 200 } },
    thresholds: { http_req_duration: ['p(95)<300'], http_req_failed: ['rate<0.01'] },
  },
};

export const options = scenarios[__ENV.SCENARIO || 'widget_config'];

export default function () {
  switch (__ENV.SCENARIO || 'widget_config') {
    case 'widget_config': {
      const res = http.get(`${BASE}/v1/public/widgets/${KEY}`, anon());
      check(res, { 'config 200': (r) => r.status === 200 });
      break;
    }
    case 'status_polling': {
      const n = __VU; // each virtual user polls its own seeded call
      const id = `00000000-0000-7000-8000-${String(100000000000 + n).slice(-12)}`;
      const res = http.get(`${BASE}/v1/public/calls/${id}`, { headers: { 'X-Caller-Token': `lt-call-${n}`, 'X-Forwarded-For': randomIp() } });
      check(res, { 'status 200': (r) => r.status === 200 });
      sleep(3);
      break;
    }
    case 'webhook_burst': {
      // The event id repeats every third iteration so two of three deliveries are replays.
      const eventId = `lt-${__ENV.RUN_ID || 'run'}-${Math.floor(__ITER / 3)}-${__VU}`;
      const body = JSON.stringify({ id: eventId, type: 'load.test.ignored' });
      const sig = crypto.hmac('sha256', FAKE_SECRET, body, 'hex');
      const res = http.post(`${BASE}/v1/webhooks/fake`, body, { headers: { 'X-Fake-Signature': sig, 'X-Forwarded-For': randomIp(), 'Content-Type': 'application/json' } });
      check(res, { 'webhook accepted': (r) => r.status >= 200 && r.status < 300 });
      break;
    }
  }
}

export function caller() {
  const started = Date.now();
  const res = http.post(`${BASE}/v1/public/widgets/${KEY}/calls`, JSON.stringify({ name: 'Load Caller', phone: '+15550000000', consent: true }), anon());
  if (res.status !== 201) {
    callsRefused.add(1);
    return;
  }
  callsCreated.add(1);
  const { call_id: id, caller_token: token } = res.json();
  // Poll like the widget does until an agent is ringing or the call is answered.
  for (let i = 0; i < 40; i++) {
    sleep(0.25);
    const s = http.get(`${BASE}/v1/public/calls/${id}`, { headers: { 'X-Caller-Token': token, 'X-Forwarded-For': randomIp() } });
    const status = s.status === 200 ? s.json().status : '';
    if (status === 'ringing' || status === 'active') {
      offerLatency.add(Date.now() - started);
      return;
    }
  }
}

// One agent: go available, heartbeat, answer whatever rings, end the call a moment later.
export function agent() {
  const n = __VU;
  http.put(`${AGENT_BASE}/v1/agent/presence`, JSON.stringify({ status: 'available' }), agentHeaders(n));
  const stop = Date.now() + 60000;
  let nextBeat = 0;
  while (Date.now() < stop) {
    if (Date.now() >= nextBeat) {
      http.post(`${AGENT_BASE}/v1/agent/presence/heartbeat`, null, agentHeaders(n));
      nextBeat = Date.now() + 5000;
    }
    const res = http.get(`${AGENT_BASE}/v1/agent/session`, agentHeaders(n));
    const offer = res.status === 200 ? res.json().offer : null;
    if (offer) {
      const accepted = http.post(`${AGENT_BASE}/v1/agent/offers/${offer.id}/accept`, null, agentHeaders(n));
      if (accepted.status === 200) {
        sleep(1);
        http.post(`${AGENT_BASE}/v1/agent/calls/${offer.call_id}/end`, null, agentHeaders(n));
      }
    }
    sleep(0.5);
  }
  http.put(`${AGENT_BASE}/v1/agent/presence`, JSON.stringify({ status: 'offline' }), agentHeaders(n));
}
