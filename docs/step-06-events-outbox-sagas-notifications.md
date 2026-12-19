# Step 6: NATS JetStream, Transactional Outbox, Transfer Sagas & Notifications (Ep 11–13)

**Companions:** [Step 6 Q&As](../interactives/interview/step-06-events-outbox-sagas-notifications.md) · [Step 6 Position](../interactives/position/step-06-events-outbox-sagas-notifications.md) · [Current Position](../interactives/position/README.md)

## Goal
Decouple microservices via NATS JetStream events published from a transactional outbox, orchestrate multi-step transfers as resumable hold-capture sagas (`cmd/transfer`), and deliver idempotent emails with a dead-letter queue (`cmd/notification`) via Mailpit.

## Mental Model
- **Dual-write problem:** Committing Postgres then calling `nats.Publish()` can crash in between—either money moves without an event, or an event fires after DB rollback. Inserting into `outbox` **inside the same Postgres tx** and relaying asynchronously guarantees at-least-once delivery.
- **Hold -> Capture saga:** Crediting Bob before checking destination state means Bob could spend funds before rollback completes. Moving money first into an escrow `holds` account keeps funds under your control until final `Capture` (or `Release` on failure).
- **Idempotent consumer + DLQ:** At-least-once delivery produces duplicates. Claim `event_id` in `notifications` PK inside a transaction before sending SMTP, and route poison messages to `dead_letters` so one bad payload never stalls the stream.

## Build Spec for Antigravity

### 1. NATS JetStream & Transactional Outbox (`internal/platform/natsx`, `events`, `outbox`)
- Event envelope JSON: `id` (UUIDv7), `type` (e.g., `wallet.deposit.completed.v1`, `transfer.completed.v1`, `transfer.failed.v1`), `aggregate_id`, `occurred_at` (UTC RFC3339Nano), `data` JSON.
- Provision **both** JetStream streams idempotently on startup (`CreateOrUpdateStream`, `FileStorage`, `LimitsPolicy`, `MaxAge: 30 * 24h`, `Duplicates: 10m`):
  - `WALLET` — subjects `["wallet.events.>"]` (e.g., `wallet.events.deposit.completed.v1`)
  - `TRANSFER` — subjects `["transfer.events.>"]` (e.g., `transfer.events.completed.v1`, `transfer.events.failed.v1`)
- `outbox` schema (added to both `wallet` and `transfer` DBs):
  - `seq BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY`, `event_id UUID UNIQUE NOT NULL`, `subject TEXT NOT NULL`, `payload JSONB NOT NULL`, `created_at TIMESTAMPTZ NOT NULL DEFAULT now()`, `published_at TIMESTAMPTZ`.
  - Partial index `CREATE INDEX idx_outbox_unpublished ON outbox (seq) WHERE published_at IS NULL;` + `AFTER INSERT` trigger calling `pg_notify('outbox', '')`.
- `Relay`: dedicated `LISTEN outbox` conn + fallback poll ticker; locks batch `SELECT ... WHERE published_at IS NULL ORDER BY seq FOR UPDATE SKIP LOCKED LIMIT 100`, publishes with `Nats-Msg-Id: <event_id>`, sets `published_at = now()`, commits.
- Update `wallet.Deposit` to append `wallet.events.deposit.completed.v1` to `wallet.outbox` inside the deposit tx.

### 2. Wallet `holds` & `HoldService` gRPC (`internal/wallet`, `proto/wallet/v1/wallet.proto`)
- Migration `db/wallet/migrations/000004_holds_and_outbox.up.sql` (+ `.down.sql`):
  - `ALTER TABLE accounts ADD COLUMN frozen BOOLEAN NOT NULL DEFAULT false;`
  - Seed `holds` system accounts (`kind = 'system'`, `name = 'holds'`, `normal_balance = 'debit'`) for `USD`, `EUR`, `GBP`, `JPY`.
  - Exact `holds` table:
    - `id UUID PRIMARY KEY` (`transfer_id` for idempotency)
    - `wallet_id UUID NOT NULL REFERENCES accounts(id)`
    - `amount BIGINT NOT NULL CHECK (amount > 0)`
    - `currency CHAR(3) NOT NULL CHECK (currency ~ '^[A-Z]{3}$')`
    - `status TEXT NOT NULL CHECK (status IN ('held','captured','released'))`
    - `created_at TIMESTAMPTZ NOT NULL DEFAULT now()`
    - `settled_at TIMESTAMPTZ`
  - Add `outbox` table + notify trigger.
- Extend `proto/wallet/v1/wallet.proto` (`make proto`) with `HoldService` served on `wallet` gRPC `:9081`:
  - `Hold(hold_id, wallet_id, amount, currency)`: lock `wallet_id` + `holds` system account in UUID sort order; verify `!frozen` and `balance >= amount`; post tx (**debit `wallet_id` -> credit `holds`**) and insert `holds` (`status = 'held'`). Idempotent if already `'held'` with matching params.
  - `Capture(hold_id, destination_wallet_id)`: lock `holds` row `FOR UPDATE`, lock `holds` system account + `destination_wallet_id` in UUID order; verify destination `!frozen` and matching currency; post tx (**debit `holds` -> credit `destination_wallet_id`**); set `status = 'captured'`, `settled_at = now()`. Idempotent if `'captured'`.
  - `Release(hold_id)`: lock `holds` row `FOR UPDATE`, lock `holds` system account + `holds.wallet_id` in UUID order; post tx (**debit `holds` -> credit `holds.wallet_id`**); set `status = 'released'`, `settled_at = now()`. Idempotent if `'released'`.
  - *Balance sign note:* Because `holds` uses `normal_balance = 'debit'`, crediting `holds` gives `account_balances.balance = -SUM(open holds)`, so `-balance == SUM(amount) WHERE status = 'held'`.

### 3. Transfer Saga & Gateway Handoff (`cmd/transfer`, `:8083`)
- `db/transfer/migrations/000001_init_transfers.up.sql` (+ `.down.sql`):
  - `transfers(id UUID PK, user_id UUID NOT NULL, from_wallet_id UUID NOT NULL, to_wallet_id UUID NOT NULL, amount BIGINT NOT NULL CHECK (amount > 0), currency CHAR(3) NOT NULL, idempotency_key TEXT NOT NULL, state TEXT NOT NULL CHECK (state IN ('pending','funds_held','completed','compensating','reversed','failed')), version INT NOT NULL DEFAULT 1, next_attempt_at TIMESTAMPTZ NOT NULL DEFAULT now(), lease_until TIMESTAMPTZ, failure_reason TEXT, created_at TIMESTAMPTZ NOT NULL DEFAULT now(), updated_at TIMESTAMPTZ NOT NULL DEFAULT now(), UNIQUE (user_id, idempotency_key))`
  - `transfer_steps(id BIGINT GENERATED ALWAYS AS IDENTITY PK, transfer_id UUID NOT NULL REFERENCES transfers(id), step TEXT NOT NULL, status TEXT NOT NULL, error TEXT, created_at TIMESTAMPTZ NOT NULL DEFAULT now())`
  - `outbox` table + notify trigger.
- Saga orchestrator & HTTP endpoints on `transfer` (`:8083`):
  - `POST /v1/transfers`: verify JWT (`user_id = sub`) and sender ownership via `WalletService.GetWallet`; require `Idempotency-Key` (`400` if absent); insert `transfers` (`pending`) handling `(user_id, idempotency_key)` conflicts idempotently; return `202 Accepted` + `Location: /v1/transfers/{id}` + JSON.
  - `GET /v1/transfers/{id}`: return state filtered by `user_id` (`404` on mismatch).
  - Worker polls due rows (`FOR UPDATE SKIP LOCKED` + lease + optimistic `version`):
    - `pending` -> `Hold` -> `funds_held` (business refusal -> `failed` + outbox `transfer.events.failed.v1`).
    - `funds_held` -> `Capture` -> `completed` + outbox `transfer.events.completed.v1` (business refusal -> `compensating`; transient gRPC error -> exponential backoff retry).
    - `compensating` -> `Release` -> `reversed` + outbox `transfer.events.failed.v1`.
- **Gateway handoff (from Step 4/5):** Switch `gateway` (`:8080`) so `POST /v1/transfers` and `GET /v1/transfers/{id}` proxy to `cmd/transfer` (`:8083`, forwarding `Authorization`, `Idempotency-Key`, `X-Request-ID`) instead of calling `wallet` direct transfer, while `wallet` serves `HoldService` on `:9081`.

### 4. Notification Service & Mailpit (`cmd/notification`, `:8084`)
- Add `mailpit` to `docker-compose.yml`:
  ```yaml
  mailpit:
    image: axllent/mailpit:v1.24
    container_name: payments-mailpit
    ports:
      - "1025:1025" # SMTP
      - "8025:8025" # Web UI & /api/v1/messages
  ```
- Add internal endpoint `GET /internal/users/{id}` on `auth` (`:8082`) returning `{"id":"...","email":"..."}`.
- `db/notification/migrations/000001_init_notifications.up.sql`:
  - `notifications(event_id UUID PK, user_id UUID NOT NULL, channel TEXT NOT NULL, sent_at TIMESTAMPTZ NOT NULL DEFAULT now())`
  - `dead_letters(id BIGINT GENERATED ALWAYS AS IDENTITY PK, stream TEXT NOT NULL, subject TEXT NOT NULL, event_id UUID, payload JSONB NOT NULL, error TEXT NOT NULL, created_at TIMESTAMPTZ NOT NULL DEFAULT now())`
- Durable pull consumers (`AckExplicit`, `MaxDeliver: 5`) on **both** `WALLET` and `TRANSFER` streams:
  - Begin tx -> `INSERT INTO notifications ... ON CONFLICT (event_id) DO NOTHING`; if `0` rows affected, commit and `Ack()` (duplicate skipped).
  - Fetch user email(s) from `auth`, send SMTP via Mailpit (`:1025`), commit tx and `Ack()`.
  - Transient error (SMTP/HTTP down) -> roll back claim and `NakWithDelay` with jitter.
  - Permanent error (bad JSON/UUID) or `numDelivered == MaxDeliver` -> insert `dead_letters` + `Term()`.
  - Support `-replay-dead-letters` CLI flag to reprocess stored DLQ rows.

## Code-Reading Checkpoints
- `internal/platform/outbox/`: confirm `FOR UPDATE SKIP LOCKED`, `Nats-Msg-Id` header, and `published_at` update stay inside one transaction.
- `internal/wallet/` (`HoldService`): confirm UUID sort lock order (`wallet_id`, `holds`), `holds` table `settled_at` transitions, and debit/credit directions.
- `internal/transfer/`: confirm `pending -> funds_held -> compensating -> reversed` writes `transfer_steps` audit rows and never releases on `Capture` transient network errors.
- `internal/notification/`: confirm `ON CONFLICT (event_id) DO NOTHING` happens before SMTP and `Term()` triggers on `MaxDeliver: 5`.

## Quick Check
- `make generate && make proto && make migrate-up` for `wallet`, `transfer`, `notification`.
- Send transfer via `:8080` -> `202 Accepted`, polls to `completed`; confirm emails in Mailpit (`http://localhost:8025` or `curl -s http://localhost:8025/api/v1/messages | jq`).

## Break-It Lab
1. **Crash between DB commit & NATS publish:** Stop `nats` (`docker compose stop nats`), complete a deposit or transfer -> Postgres commits `outbox` row with `published_at IS NULL`; restart `nats` -> `Relay` drains backlog automatically without duplicate events.
2. **Capture refusal compensation:** Mark Bob's destination wallet `frozen = true` in Postgres, transfer Alice -> Bob -> `Hold` succeeds (`funds_held`), `Capture` refuses -> saga moves `compensating -> reversed`, `Release` restores Alice's balance, `transfer.events.failed.v1` fires.
3. **Mailpit outage & replay:** `docker compose stop mailpit`, send transfer -> transfer still reaches `completed`; restart `mailpit` -> retry delivers **exactly one** email each to sender and receiver.
4. **Poison message & DLQ replay:** Publish malformed/unknown-user payload to `transfer.events.completed.v1` -> after 5 deliveries row lands in `dead_letters` (`Term()`), healthy events keep flowing; fix/inspect and run `go run ./cmd/notification -replay-dead-letters`.

## Interview Prep
- **What is the dual-write problem and how does the outbox solve it?** Writing DB + broker separately is non-atomic; storing the event in `outbox` inside the same DB transaction plus a `SKIP LOCKED` relay prevents lost or phantom events.
- **Why hold funds before capturing in a transfer saga?** Prevents having to claw back already-spent funds from a recipient; compensation simply releases your own escrow hold.
