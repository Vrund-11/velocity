#!/usr/bin/env bash
set -euo pipefail

TOXIPROXY_URL="${TOXIPROXY_URL:-http://localhost:8474}"

echo "[GameDay T+10s] Injecting +300ms (+/-100ms jitter) latency on transfer & wallet-grpc..."
sleep 10
curl -fsS -X POST "$TOXIPROXY_URL/proxies/transfer/toxics" -H "Content-Type: application/json" \
  -d '{"name":"lat_transfer","type":"latency","stream":"downstream","attributes":{"latency":300,"jitter":100}}' >/dev/null
curl -fsS -X POST "$TOXIPROXY_URL/proxies/wallet-grpc/toxics" -H "Content-Type: application/json" \
  -d '{"name":"lat_wallet","type":"latency","stream":"downstream","attributes":{"latency":300,"jitter":100}}' >/dev/null

echo "[GameDay T+20s] Injecting 5s timeout toxic on wallet-grpc..."
sleep 10
curl -fsS -X POST "$TOXIPROXY_URL/proxies/wallet-grpc/toxics" -H "Content-Type: application/json" \
  -d '{"name":"timeout_wallet","type":"timeout","stream":"downstream","attributes":{"timeout":100}}' >/dev/null
sleep 5
curl -fsS -X DELETE "$TOXIPROXY_URL/proxies/wallet-grpc/toxics/timeout_wallet" >/dev/null || true

echo "[GameDay T+30s] SIGKILL wallet for 5s then restart..."
sleep 5
docker compose kill -s SIGKILL wallet
sleep 5
docker compose start wallet

echo "[GameDay T+45s] SIGKILL transfer for 5s then restart..."
sleep 10
docker compose kill -s SIGKILL transfer
sleep 5
docker compose start transfer

echo "[GameDay T+60s] Stop NATS for 10s then restart..."
sleep 10
docker compose stop nats
sleep 10
docker compose start nats

echo "[GameDay T+75s] Restart Postgres, heal all toxics, and allow convergence..."
sleep 5
docker compose restart postgres
curl -fsS -X DELETE "$TOXIPROXY_URL/proxies/transfer/toxics/lat_transfer" >/dev/null || true
curl -fsS -X DELETE "$TOXIPROXY_URL/proxies/wallet-grpc/toxics/lat_wallet" >/dev/null || true

echo "[GameDay Complete] Fault schedule finished."
