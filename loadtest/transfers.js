import http from 'k6/http';
import { check, fail } from 'k6';

const BASE_URL = __ENV.BASE_URL || 'http://localhost:8080';
const POOL_SIZE = Number(__ENV.USER_POOL_SIZE || 60);

export const options = {
  scenarios: {
    transfers: {
      executor: 'ramping-arrival-rate',
      startRate: 10,
      timeUnit: '1s',
      preAllocatedVUs: 50,
      maxVUs: 200,
      stages: [
        { target: 50, duration: '15s' },
        { target: 150, duration: '30s' },
        { target: 0, duration: '10s' },
      ],
    },
  },
  thresholds: {
    http_req_failed: ['rate<0.01'],
    http_req_duration: ['p(95)<200', 'p(99)<500'],
  },
};

export function setup() {
  const runID = Date.now();
  const users = [];

  for (let i = 0; i < POOL_SIZE; i++) {
    const email = `k6-${runID}-${i}@example.com`;
    const signRes = http.post(
      `${BASE_URL}/v1/auth/register`,
      JSON.stringify({ email, password: 'Password123!' }),
      { headers: { 'Content-Type': 'application/json' } }
    );
    if (signRes.status !== 201) {
      fail(`signup ${i} failed: ${signRes.status} ${signRes.body}`);
    }
    const token = signRes.json('access_token');
    const authHeaders = {
      'Content-Type': 'application/json',
      Authorization: `Bearer ${token}`,
    };

    const wRes = http.post(
      `${BASE_URL}/v1/wallets`,
      JSON.stringify({ name: `k6-wallet-${i}`, currency: 'USD' }),
      { headers: authHeaders }
    );
    if (wRes.status !== 201) {
      fail(`wallet ${i} failed: ${wRes.status} ${wRes.body}`);
    }
    const walletId = wRes.json('id');

    const dRes = http.post(
      `${BASE_URL}/v1/wallets/${walletId}/deposits`,
      JSON.stringify({
        amount: 2000000,
        reference_id: `k6-seed-${runID}-${i}`,
        description: 'k6 initial funding',
      }),
      {
        headers: {
          ...authHeaders,
          'Idempotency-Key': `k6-dep-${runID}-${i}`,
        },
      }
    );
    if (dRes.status !== 201) {
      fail(`deposit ${i} failed: ${dRes.status} ${dRes.body}`);
    }
    users.push({ token, walletId });
  }

  return { runID, users };
}

export default function (data) {
  const idx = (__VU * 1000003 + __ITER) % data.users.length;
  const sender = data.users[idx];
  const receiver = data.users[(idx + 1) % data.users.length];

  const res = http.post(
    `${BASE_URL}/v1/transfers`,
    JSON.stringify({
      from_wallet_id: sender.walletId,
      to_wallet_id: receiver.walletId,
      amount: 100,
      description: 'k6 load transfer',
    }),
    {
      headers: {
        'Content-Type': 'application/json',
        Authorization: `Bearer ${sender.token}`,
        'Idempotency-Key': `k6-${data.runID}-${__VU}-${__ITER}`,
      },
    }
  );

  check(res, {
    'transfer accepted (202)': (r) => r.status === 202,
  });
}
