# Step 2: Double-Entry Ledger Schema & Migrations (PostgreSQL) (Ep 2)

**Companions:** [Step 2 Q&As](../interactives/interview/step-02-double-entry-ledger.md) · [Step 2 Position](../interactives/position/step-02-double-entry-ledger.md) · [Current Position](../interactives/position/README.md)

## Goal
Give each microservice its own isolated PostgreSQL database and enforce double-entry accounting invariants inside the database itself so corrupted money rows are physically impossible.

## Mental Model (Plain English)
- **Database-per-service:** Even on one Postgres container during local dev, `wallet`, `auth`, `transfer`, `notification`, and `webhook` own separate databases—no cross-service SQL joins allowed.
- **Integer cents (`BIGINT`):** Binary floating-point (`0.1 + 0.2`) introduces rounding drift. Store minor units (`$25.50` = `2550` cents).
- **Accounting Sign Convention (`normal_balance`):**
  - **Customer wallets** represent a system **liability** (money the platform owes the user) → `normal_balance = 'credit'`. Crediting a customer wallet adds to its balance; debiting subtracts from it.
  - **System offset/escrow accounts** (`settlement`, `holds`, and later `fx`) represent contra/asset tracking → `normal_balance = 'debit'`. Debiting them adds to their balance; crediting subtracts from it.
  - Exact `account_balances` view formula:
    ```sql
    COALESCE(SUM(CASE WHEN e.direction = a.normal_balance THEN e.amount ELSE -e.amount END), 0)::BIGINT AS balance
    ```
  - *Worked example (`$25.00` deposit = `2500`):* Post `debit 2500` on `settlement` (`normal_balance='debit'` → `+2500`) and `credit 2500` on Alice's wallet (`normal_balance='credit'` → `+2500`). Total debits (`2500`) == total credits (`2500`).
- **Append-only + Deferred trigger:** Instead of `UPDATE accounts SET balance = ...`, every movement writes paired debit + credit rows checked at `COMMIT` time (`DEFERRABLE INITIALLY DEFERRED`). Checking at `COMMIT` lets you `INSERT` the transaction row, then entry #1, then entry #2 before the ledger validates balance.

## Build Spec for Antigravity

### 1. Per-Service Databases (`deploy/postgres/01-databases.sql`)
Create `deploy/postgres/01-databases.sql` including all 5 service databases upfront (including `webhook` for Step 9 so you don't have to wipe volumes later):
```sql
CREATE DATABASE wallet;
CREATE DATABASE auth;
CREATE DATABASE transfer;
CREATE DATABASE notification;
CREATE DATABASE webhook;
```
- Mount `./deploy/postgres:/docker-entrypoint-initdb.d:ro` under `postgres.volumes` in `docker-compose.yml`.
- Recreate the Postgres volume once (`docker compose down -v && docker compose up -d --wait`) so Postgres executes `01-databases.sql` on fresh init.

### 2. Migrations & `Makefile`
- Store per-service SQL files under `db/<service>/migrations/` (`000001_...up.sql` / `.down.sql`).
- Create `Makefile` at repo root supporting `SERVICE ?= wallet` (`wallet`, `auth`, `transfer`, `notification`, `webhook`):
  - `MIGRATIONS_DIR := db/$(SERVICE)/migrations`
  - `DB_URL := postgres://payments:payments@localhost:5432/$(SERVICE)?sslmode=disable`
  - Validate `SERVICE` belongs to `{wallet,auth,transfer,notification,webhook}` (or map cleanly via `DB_URL`) so typos fail fast.
  - Targets:
    - `migrate-up`: apply all pending `.up.sql` files (`migrate -path $(MIGRATIONS_DIR) -database "$(DB_URL)" up`)
    - `migrate-down`: roll back 1 step (`migrate -path $(MIGRATIONS_DIR) -database "$(DB_URL)" down 1`)
    - `migrate-version`: print current migration version
    - `migrate-new`: `migrate create -ext sql -dir $(MIGRATIONS_DIR) -seq $(NAME)`
  - **Docker runner fallback** (if `migrate` CLI is not installed locally):
    `docker run --rm --network host -v "$(CURDIR)/$(MIGRATIONS_DIR):/migrations" migrate/migrate -path=/migrations -database "postgres://payments:payments@host.docker.internal:5432/$(SERVICE)?sslmode=disable" up` (on Windows Docker Desktop, prefer `host.docker.internal:5432` instead of `localhost`).

### 3. `db/wallet/migrations/000001_init_ledger.up.sql` (+ `.down.sql`)
Wrap in `BEGIN; ... COMMIT;`:
- Enum `entry_direction` (`'debit'`, `'credit'`).
- Table `accounts`:
  - `id UUID PRIMARY KEY DEFAULT gen_random_uuid()`
  - `owner_id UUID` (nullable for system accounts)
  - `name TEXT NOT NULL`
  - `currency CHAR(3) NOT NULL CHECK (currency ~ '^[A-Z]{3}$')`
  - `normal_balance entry_direction NOT NULL`
  - `created_at TIMESTAMPTZ NOT NULL DEFAULT now()`
  - `UNIQUE (id, currency)` + index on `owner_id`.
- Table `transactions`:
  - `id UUID PRIMARY KEY DEFAULT gen_random_uuid()`, `description TEXT NOT NULL`, `created_at TIMESTAMPTZ NOT NULL DEFAULT now()`.
- Table `entries`:
  - `id BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY`
  - `transaction_id UUID NOT NULL REFERENCES transactions(id)`
  - `account_id UUID NOT NULL`
  - `direction entry_direction NOT NULL`
  - `amount BIGINT NOT NULL CHECK (amount > 0)`
  - `currency CHAR(3) NOT NULL`
  - `FOREIGN KEY (account_id, currency) REFERENCES accounts(id, currency)` (blocks cross-currency posts).
  - Indexes on `transaction_id` and `account_id`.
- **Deferred Constraint Trigger** (`CREATE CONSTRAINT TRIGGER ... AFTER INSERT ... DEFERRABLE INITIALLY DEFERRED`) on `transactions` and `entries`:
  - Reject transactions with zero entries (`COUNT(*) = 0`).
  - Group entries by `currency` and assert `SUM(CASE WHEN direction='debit' THEN amount ELSE 0 END) = SUM(CASE WHEN direction='credit' THEN amount ELSE 0 END)`; raise SQLSTATE `23514` (`check_violation`) if unbalanced.
- **Append-Only Trigger**: `BEFORE UPDATE OR DELETE` on `transactions` and `entries` raising an exception (`ledger is append-only; post a reversing transaction`).
- View `account_balances`:
  - `SELECT a.id AS account_id, a.currency, COALESCE(SUM(CASE WHEN e.direction = a.normal_balance THEN e.amount ELSE -e.amount END), 0)::BIGINT AS balance FROM accounts a LEFT JOIN entries e ON e.account_id = a.id GROUP BY a.id, a.currency;`
- Write `000001_init_ledger.down.sql` dropping view, triggers, trigger functions, tables, and enum in reverse dependency order inside `BEGIN; ... COMMIT;`.

## Code-Reading Checkpoints
1. `deploy/postgres/01-databases.sql`: Confirm all 5 DBs (`wallet`, `auth`, `transfer`, `notification`, `webhook`) exist.
2. `000001_init_ledger.up.sql`: Verify the balance trigger is `CONSTRAINT TRIGGER ... DEFERRABLE INITIALLY DEFERRED` (not `BEFORE` or immediate `AFTER`) and raises `USING ERRCODE = '23514'` on both zero-entry and unbalanced transactions.
3. `000001_init_ledger.up.sql`: Verify the composite `FOREIGN KEY (account_id, currency) REFERENCES accounts(id, currency)` and `account_balances` `CASE WHEN e.direction = a.normal_balance` sign logic.

## Quick Check
- `make migrate-up && make migrate-down && make migrate-up` succeeds cleanly (`wallet` DB at version `1`).
- `docker compose exec postgres psql -U payments -d wallet -c "\l"` lists `wallet`, `auth`, `transfer`, `notification`, `webhook`.
- `docker compose exec postgres psql -U payments -d wallet -c "\dv"` shows `account_balances`.

## Break-It Lab (Try to Break It in `psql`)
Open a shell in `wallet`: `docker compose exec postgres psql -U payments -d wallet`. Seed two scratch USD accounts (`a1` credit, `a2` debit) and verify Postgres blocks all **5** attacks:
```sql
INSERT INTO accounts (id, name, currency, normal_balance) VALUES
  ('11111111-1111-1111-1111-111111111111', 'test-wallet', 'USD', 'credit'),
  ('22222222-2222-2222-2222-222222222222', 'test-offset', 'USD', 'debit');
```
1. **Zero-entry tx:**
   ```sql
   BEGIN;
   INSERT INTO transactions (description) VALUES ('empty tx');
   COMMIT; -- MUST FAIL (zero entries, SQLSTATE 23514)
   ```
2. **Unbalanced tx (`23514`):**
   ```sql
   BEGIN;
   WITH tx AS (INSERT INTO transactions (description) VALUES ('one-sided') RETURNING id)
   INSERT INTO entries (transaction_id, account_id, direction, amount, currency)
   SELECT id, '11111111-1111-1111-1111-111111111111', 'credit', 1000, 'USD' FROM tx;
   COMMIT; -- MUST FAIL with SQLSTATE 23514
   ```
3. **Negative/zero amount:**
   ```sql
   BEGIN;
   WITH tx AS (INSERT INTO transactions (description) VALUES ('neg') RETURNING id)
   INSERT INTO entries (transaction_id, account_id, direction, amount, currency)
   SELECT id, '11111111-1111-1111-1111-111111111111', 'credit', -500, 'USD' FROM tx;
   ROLLBACK; -- Fails immediately on CHECK (amount > 0)
   ```
4. **Currency mismatch (`EUR` entry on `USD` account):**
   ```sql
   BEGIN;
   WITH tx AS (INSERT INTO transactions (description) VALUES ('fx-leak') RETURNING id)
   INSERT INTO entries (transaction_id, account_id, direction, amount, currency)
   SELECT id, '11111111-1111-1111-1111-111111111111', 'credit', 100, 'EUR' FROM tx;
   ROLLBACK; -- Fails composite FK (account_id, currency)
   ```
5. **`UPDATE`/`DELETE` tampering on `entries`:**
   ```sql
   UPDATE entries SET amount = 999999; -- Fails append-only trigger
   DELETE FROM entries;                -- Fails append-only trigger
   ```
*(Clean up scratch rows via `make migrate-down && make migrate-up` after testing.)*

## Interview Prep
- **Why integer cents (`BIGINT`) instead of floats?** Binary floats (`float64`) cannot represent base-10 fractions accurately (`0.1 + 0.2 != 0.3`). Integer minor units are exact.
- **Why derive balances from append-only entries instead of mutating a `balance` column?** Mutating one column destroys audit history and invites lost updates; append-only entries guarantee full auditability and provable reconciliation.
- **Why `DEFERRABLE INITIALLY DEFERRED`?** Individual `entries` rows are unbalanced mid-transaction; deferring checks until `COMMIT` validates the whole multi-row transaction atomically.
