# Step 3: Type-Safe SQL (`sqlc` + `pgx`), Config, Logging & Wallet API (Ep 3–5)

**Companions:** [Step 3 Q&As](../interactives/interview/step-03-sqlc-config-and-wallet-api.md) · [Step 3 Position](../interactives/position/step-03-sqlc-config-and-wallet-api.md) · [Current Position](../interactives/position/README.md)

## Goal
Wire Go to PostgreSQL using compile-time safe SQL (`sqlc` + `pgxpool`), add shared config/logging/error/HTTP platform packages, and ship the Wallet REST API with keyset-paginated ledger entries.

## Mental Model (Plain English)
- **`sqlc` vs ORMs:** ORMs hide SQL behind reflection, invite N+1 queries, and obscure transaction locks. `sqlc` parses your real `.sql` files at build time and emits zero-reflection Go methods over `pgx/v5`.
- **Structured errors (`apperr`):** Business logic returns typed domain errors (`NotFound`, `ValidationError`) without importing `net/http`. `httpx.Error` translates them into consistent HTTP codes (`404`/`409`/`422`/`500`) while hiding internal causes from callers.
- **Keyset pagination vs `OFFSET`:** `OFFSET 10000` scans and discards 10,000 rows and duplicates rows whenever new entries insert at the top. Keyset paging (`WHERE id < $cursor ORDER BY id DESC`) jumps straight to the next page via the primary-key index in `O(log N)`.

## Build Spec for Antigravity

### 1. Shared Platform Packages (`internal/platform/`)
- `config/`: typed env reader (`String`, `Required`, `OneOf`, generic `Parse`) collecting **all** missing/invalid env vars and failing once at startup with the complete list.
- `logging/`: `log/slog` builder (text in `dev`, JSON in `prod`) with `service`, `version`, and custom `ContextHandler` extracting `request_id` (and later `trace_id`/`span_id`).
- `apperr/`: typed errors (`NotFound` → `404`, `Conflict` → `409`, `Unauthenticated` → `401`, `Forbidden` → `403`, `ValidationError` → `422`, `RuleError` → `422`, unexpected → `500`). Each holds `Code`, safe `Message`, optional `Details`, and wrapped internal `Err`.
- `httpx/`:
  - Middleware chain: `RequestID` → `AccessLog` → `Recover`.
  - `DecodeJSON(r, &dst)`: wrap `r.Body` in `http.MaxBytesReader(w, r.Body, 1<<20)` (`1MB`), use `dec.DisallowUnknownFields()`, decode once, then confirm a second `dec.Decode(&struct{}{})` returns `io.EOF` (rejects trailing JSON tokens).
  - `WriteJSON(w, status, v)` and `Error(w, r, err)` returning the standard envelope:
    ```json
    {"error":{"code":"validation_error","message":"invalid request","details":{"currency":"unsupported currency"},"request_id":"req-123"}}
    ```
- `postgres/`: `NewPool(ctx, dsn, maxConns)` wrapping `pgxpool` (min/max conns, max conn lifetime + jitter, health check period, connect timeout, startup `Ping`).

### 2. `sqlc.yaml`, Migration 2 & Queries
Create `sqlc.yaml` at repo root and add `generate: sqlc generate` to `Makefile`:
```yaml
version: "2"
sql:
  - engine: "postgresql"
    schema: "db/wallet/migrations"
    queries: "db/wallet/queries"
    gen:
      go:
        package: "walletdb"
        out: "internal/wallet/walletdb"
        sql_package: "pgx/v5"
        emit_json_tags: true
        emit_interface: true
        overrides:
          - db_type: "uuid"
            go_type: "github.com/google/uuid.UUID"
          - db_type: "timestamptz"
            go_type: "time.Time"
```
- Migration `db/wallet/migrations/000002_wallets.up.sql` (+ `.down.sql`):
  - Enum `account_kind` (`'wallet'`, `'system'`), column `kind account_kind NOT NULL DEFAULT 'wallet'`.
  - `CHECK` constraint tying `kind = 'wallet'` ↔ `owner_id IS NOT NULL` and `kind = 'system'` ↔ `owner_id IS NULL`.
  - Partial unique indexes: `(owner_id, currency) WHERE kind = 'wallet'` and `(name, currency) WHERE kind = 'system'`.
  - Seed `settlement` system accounts (`kind = 'system'`, `normal_balance = 'debit'`) for `USD`, `EUR`, `GBP`, `JPY`.
- Queries (`db/wallet/queries/`): create account, get wallet by ID (`WHERE id = $1 AND kind = 'wallet'`), get system account by `(name, currency)`, get balance from `account_balances`, create tx, insert entry, list entries via keyset (`WHERE account_id = $1 AND ($2::bigint = 0 OR id < $2) ORDER BY id DESC LIMIT $3`).

### 3. Wallet Service, Endpoints & Keyset Paging (`internal/wallet/`)
- `store.go` / `ledger.go`: `InTx` helper (`BeginTx`, `defer Rollback`, `Commit`) + ledger persistence.
- `service.go`:
  - `CreateWallet(ownerID, name, currency)` validates currency (`USD`/`EUR`/`GBP`/`JPY`) and non-empty `name`.
  - `Deposit(walletID, amount, referenceID, description)`: validates `amount > 0` and external `reference_id`, persists source tracking (e.g., recording `reference_id` in `transactions.description` or metadata tag `[ref:<reference_id>]` for audit lookup), debits `settlement`, credits user wallet.
  - Rejects `system` accounts on all wallet endpoints (`NotFound` → `404`).
- **Opaque Keyset Cursor Format:** Encode the last returned entry's `int64` `id` via base64 (`base64.RawURLEncoding.EncodeToString([]byte(strconv.FormatInt(lastID, 10)))`). Fetch `limit + 1` rows (`default 20`, `max 100`) ordered `id DESC`; if `len > limit`, trim to `limit` and return `next_cursor`, otherwise omit/`""`. Invalid base64 or `<= 0` cursor returns `ValidationError` (`422`).
- **HTTP Endpoints & Exact JSON Payloads (`internal/wallet/http.go`):**
  1. `POST /v1/wallets` → `201 Created`:
     - Req: `{"owner_id":"<uuid>","name":"Primary USD","currency":"USD"}`
     - Res: `{"id":"<uuid>","owner_id":"<uuid>","name":"Primary USD","currency":"USD","created_at":"..."}`
  2. `GET /v1/wallets/{id}` → `200 OK`:
     - Res: `{"id":"<uuid>","owner_id":"<uuid>","name":"Primary USD","currency":"USD","created_at":"..."}`
  3. `GET /v1/wallets/{id}/balance` → `200 OK`:
     - Res: `{"wallet_id":"<uuid>","currency":"USD","balance":3550}`
  4. `POST /v1/wallets/{id}/deposits` → `201 Created`:
     - Req: `{"amount":2500,"reference_id":"ach-001","description":"Initial funding"}`
     - Res: `{"transaction_id":"<uuid>","wallet_id":"<uuid>","amount":2500,"currency":"USD","reference_id":"ach-001","balance":2500}`
  5. `GET /v1/wallets/{id}/entries?limit=20&cursor=...` → `200 OK`:
     - Res: `{"entries":[{"id":42,"transaction_id":"<uuid>","direction":"credit","amount":1050,"currency":"USD","created_at":"..."}],"next_cursor":"NDE"}`
- Wire `cmd/wallet/main.go`: `/healthz` (always `200`, no DB call) and `/readyz` (pings Postgres pool).
- **Test expectations:** Unit tests for `config`/`httpx` + `httptest` suite (`internal/wallet/http_test.go`) covering valid wallet creation/deposit/balance/entries, malformed/unknown-field JSON rejection, invalid cursor `422`, `system` account `404`, and mocked/fake store checks.

## Code-Reading Checkpoints
1. `sqlc.yaml` & `internal/wallet/walletdb/`: Confirm `pgx/v5`, `uuid.UUID`, `time.Time`, and `Querier` interface are generated cleanly.
2. `internal/platform/httpx/`: Inspect `DecodeJSON` (`MaxBytesReader`, `DisallowUnknownFields`, trailing-token check) and `Error` (verifying internal DB errors log server-side and return generic `500` without leaking details).
3. `internal/wallet/service.go`: Verify `GetWallet`/`GetBalance`/`Deposit`/`ListEntries` filter `kind = 'wallet'` so system accounts are invisible.

## Quick Check
- `make generate && make migrate-up && go test ./...` passes.
- Create wallet → deposit `2500` (`reference_id: "ach-1"`) + `1050` (`"ach-2"`) → balance `3550` → page entries with `limit=1` via `next_cursor`.

## Break-It Lab (Try to Break It)
1. **Unknown JSON field:** `POST /v1/wallets` with `{"owner_id":"...","name":"x","currency":"USD","extra":true}` → `400`/`422` `apperr` envelope.
2. **Oversized `>1MB` payload:** Pipe a `1.5MB` JSON body to `POST /v1/wallets` → `MaxBytesReader` cuts off request (`413` / `400`) without reading full RAM.
3. **Trailing JSON garbage:** Send `{"owner_id":"...","name":"x","currency":"USD"}{"rogue":1}` → rejected (`400`) by trailing-token check.
4. **System account leak:** Look up `settlement` UUID in Postgres and call `GET /v1/wallets/<settlement-uuid>` → must return `404`, never exposing house balance.
5. **Keyset stability & invalid cursor:** Query `?cursor=not-valid` → returns `422` (not `500`). Fetch page 1 (`limit=1`), insert a new deposit, then fetch page 2 using `next_cursor` → page 2 still returns the exact prior entry (whereas `OFFSET 1` would duplicate entry #1).

## Interview Prep
- **Why `sqlc` over GORM?** Compile-time verified SQL, zero reflection overhead, and explicit control over Postgres locking and transactions.
- **Why keyset pagination over `OFFSET`?** `O(log N)` index seek speed and zero duplicate/skipped rows when new ledger entries arrive mid-scroll.
