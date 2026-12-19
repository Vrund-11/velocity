# Step 3 Position — `sqlc` + `pgx`, Platform Packages & Wallet API

Completed: **Yes (`2026-12-19`)** · [Step 3 Spec](../../docs/step-03-sqlc-config-and-wallet-api.md) · [Step 3 Q&As](../interview/step-03-sqlc-config-and-wallet-api.md) · [Overall Position](README.md)

---

### Where We Stood Before Step 3
- `Step 2` double-entry tables and triggers lived inside Postgres, but no Go code connected to Postgres or exposed wallet endpoints.

### What Was Implemented in Step 3
- **Shared Platform (`internal/platform/`):**
  - [config/config.go](../../internal/platform/config/config.go) — Collects all missing/invalid env vars cleanly at startup (+ `config_test.go`).
  - [logging/logging.go](../../internal/platform/logging/logging.go) — `slog` builder (text/JSON) with `ContextHandler` injecting `request_id`, `trace_id`, `span_id`.
  - [apperr/apperr.go](../../internal/platform/apperr/apperr.go) — Typed HTTP-agnostic errors (`400`, `401`, `403`, `404`, `409`, `413`, `422`, `500`).
  - [httpx/httpx.go](../../internal/platform/httpx/httpx.go) — `RequestID -> AccessLog -> Recover`, strict `DecodeJSON` (`1MB`, `DisallowUnknownFields`, single-object), JSON error envelopes (+ `httpx_test.go`).
  - [postgres/postgres.go](../../internal/platform/postgres/postgres.go) — `pgxpool` with lifetime jitter & ping + `InTx` helper + SQLSTATE check.
- **SQL & Codegen:**
  - [sqlc.yaml](../../sqlc.yaml), [db/wallet/queries/wallet.sql](../../db/wallet/queries/wallet.sql), generated `internal/wallet/walletdb/*`.
  - [db/wallet/migrations/000002_wallets.up.sql](../../db/wallet/migrations/000002_wallets.up.sql) & `.down.sql` — `account_kind` (`wallet`/`system`), partial unique indexes, seeded `settlement` accounts (`USD`, `EUR`, `GBP`, `JPY`).
- **Wallet Domain & Endpoints (`internal/wallet/`, `cmd/wallet/main.go`):**
  - `POST /v1/wallets`, `GET /v1/wallets/{id}`, `GET /v1/wallets/{id}/balance`, `POST /v1/wallets/{id}/deposits`, `GET /v1/wallets/{id}/entries` (base64url keyset cursor), `GET /readyz`.

### Verified Checks
- `make generate` & `make migrate-up` (version `2`) → PASS.
- `go test -v ./...` → PASS (`cmd/wallet`, `internal/platform/config`, `internal/platform/httpx`, `internal/wallet`).
- Live Postgres E2E & Break-It Lab → `GET /readyz` (`ready`), `POST /v1/wallets`, deposits (`2500 + 1050 = 3550`), keyset stability after concurrent `500` deposit, unknown JSON (`400`), trailing JSON (`400`), `1.5MB` payload (`413`), invalid cursor (`422`), `settlement` UUID query (`404`).

### What Is Left (`7` Coding Steps Remaining)
- Next: [Step 4](../../docs/step-04-concurrency-and-idempotency.md) — Concurrent transfers (`Read Committed` + UUID-ordered `FOR UPDATE` row locks + `40001`/`40P01` retry + atomic Postgres + Redis idempotency).
