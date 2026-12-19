# Step 2 Position — Double-Entry Ledger Schema & Migrations

Completed: **Yes (`2026-12-19`)** · [Step 2 Spec](../../docs/step-02-double-entry-ledger.md) · [Step 2 Q&As](../interview/step-02-double-entry-ledger.md) · [Overall Position](README.md)

---

### Where We Stood Before Step 2
- `Step 1` containers and `/healthz` skeleton ran, but Postgres held only one empty default database and zero tables, constraints, or migrations existed.

### What Was Implemented in Step 2
- [deploy/postgres/01-databases.sql](../../deploy/postgres/01-databases.sql) — Creates 5 isolated DBs on container init (`wallet`, `auth`, `transfer`, `notification`, `webhook`).
- [docker-compose.yml](../../docker-compose.yml) — Mounts `./deploy/postgres:/docker-entrypoint-initdb.d:ro` and exposes Postgres on `${POSTGRES_HOST_PORT:-5433}:5432` to avoid conflict with Windows host `postgresql-x64-18` on `:5432`.
- [Makefile](../../Makefile) — Validates `SERVICE` (`wallet|auth|transfer|notification|webhook`) and runs `compose-up`, `compose-down`, `migrate-up`, `migrate-down`, `migrate-version`, `migrate-new`, and `sqlc`.
- [db/wallet/migrations/000001_init_ledger.up.sql](../../db/wallet/migrations/000001_init_ledger.up.sql) & [.down.sql](../../db/wallet/migrations/000001_init_ledger.down.sql):
  - `entry_direction` ENUM, `accounts` (`BIGINT` minor-unit ledger, `UNIQUE (id, currency)`), `transactions`, `entries` (`CHECK (amount > 0)`, composite FK `(account_id, currency)`).
  - Deferred `CONSTRAINT TRIGGER` (`check_transaction_balance()` — blocks empty tx + unbalanced currency entries with `23514`).
  - Append-only `BEFORE UPDATE OR DELETE` trigger (`prevent_ledger_mutation()`).
  - `account_balances` view using `normal_balance` sign convention.

### Verified Checks
- `make migrate-up` → `make migrate-down` → `make migrate-up` (`wallet` version `1`).
- Valid `$25.00` deposit (`settlement` debit `2500`, `alice` credit `2500`) verified via `account_balances`.
- All `5` Break-It attacks blocked by Postgres: empty tx (`23514`), unbalanced tx (`23514`), negative amount (`entries_amount_check`), `EUR` entry on `USD` account (composite FK), `UPDATE`/`DELETE` on `entries` (`append-only`).

### What I Can Do Right Now
- Run reversible SQL migrations per microservice via `make migrate-up` / `make migrate-down`.
- Prove at the database engine level that unbalanced, tampered, negative, or cross-currency ledger entries cannot commit.

### What Is Left (`8` Coding Steps Remaining)
- Next: [Step 3](../../docs/step-03-sqlc-config-and-wallet-api.md) — `sqlc` + `pgxpool` codegen, `internal/platform/*` (`config`, `logging`, `apperr`, `httpx`, `postgres`), settlement account seed, and Wallet REST endpoints (`:8081`).
