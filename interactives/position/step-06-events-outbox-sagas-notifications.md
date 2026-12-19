# Step 6 Position — Outbox, NATS JetStream, Transfer Sagas & Notifications

Completed: **Yes (`2026-12-19`)** · [Step 6 Spec](../../docs/step-06-events-outbox-sagas-notifications.md) · [Step 6 Q&As](../interview/step-06-events-outbox-sagas-notifications.md) · [Overall Position](README.md)

---

### Where We Stood Before Step 6
- `Step 5` had synchronous `auth`, `gateway`, and `wallet` gRPC, but transfers executed synchronously inside `wallet` without asynchronous saga compensation, reliable event publishing, or email notifications.

### What Was Implemented in Step 6
- **NATS JetStream & Outbox ([events](../../internal/platform/events/events.go), [natsx](../../internal/platform/natsx/natsx.go), [outbox](../../internal/platform/outbox/outbox.go)):**
  - UUIDv7 envelopes, `WALLET` & `TRANSFER` FileStorage streams (`30d` retention, `10m` dedup), `LISTEN outbox` + `FOR UPDATE SKIP LOCKED` relay with `Nats-Msg-Id` deduplication.
  - Updated `wallet.Deposit` to append `wallet.events.deposit.completed.v1` inside the deposit tx.
- **Wallet Holds & `HoldService` ([000004_holds_and_outbox](../../db/wallet/migrations/000004_holds_and_outbox.up.sql), [holds.go](../../internal/wallet/holds.go)):**
  - Added `accounts.frozen`, `holds` system accounts (`USD`/`EUR`/`GBP`/`JPY`), `holds` table, and idempotent `Hold`/`Capture`/`Release` RPCs on `:9081`.
- **Transfer Saga ([cmd/transfer](../../cmd/transfer/main.go) `:8083`, [internal/transfer/](../../internal/transfer/worker.go)):**
  - [000001_init_transfers](../../db/transfer/migrations/000001_init_transfers.up.sql), `sqlc` `transferdb`, `POST /v1/transfers` (`202 Accepted`), `GET /v1/transfers/{id}`, resumable `SKIP LOCKED` saga worker (`pending -> funds_held -> completed` / `compensating -> reversed`), + Gateway reverse proxy handoff ([gateway.go](../../internal/gateway/gateway.go)).
- **Notification & Mailpit ([cmd/notification](../../cmd/notification/main.go) `:8084`, [internal/notification/](../../internal/notification/worker.go), `auth` `/internal/users/{id}`):**
  - Added `mailpit` (`:1025`, `:8025`) to [docker-compose.yml](../../docker-compose.yml).
  - Pull consumers (`AckExplicit`, `MaxDeliver: 5`) with `ON CONFLICT DO NOTHING` dedup, Mailpit SMTP delivery, `dead_letters` DLQ + `-replay-dead-letters`.

### Verified Checks
- `make proto`, `make generate`, migrations (`wallet` v4, `transfer` v1, `notification` v1), `go vet ./...`, `staticcheck ./...`, `go test -count=1 ./...` → **ALL PASS**.
- Verified `TestHoldCaptureAndFrozenCompensationRelease`, `TestTransferSagaCompletedAndFrozenCompensation`, and `TestNotificationDedupAndDLQReplay`.
- Live 5-service E2E run: `gateway -> auth -> wallet -> transfer -> outbox -> NATS -> notification -> Mailpit` completed end-to-end with `3` verified emails delivered (`Deposit`, `Transfer sent`, `Transfer received`).

### What Is Left (`4` Coding Steps Remaining)
- Next: [Step 7](../../docs/step-07-observability.md) — OpenTelemetry W3C sync + async tracing (`trace_context JSONB`), Jaeger (`:16686`), Prometheus (`:9090`), and Grafana (`:3000`) *(Milestone 2 Cutoff)*.
