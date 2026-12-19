# Step 2 Interview Q&As — Double-Entry Ledger & Postgres Triggers

Back to [Step 2 Spec](../../docs/step-02-double-entry-ledger.md) · [Current Position](../position/README.md) · [Step 2 Position](../position/step-02-double-entry-ledger.md)

---

### Q1. Why store money as `BIGINT` cents instead of `float64` or `NUMERIC`?
**Short Answer:** Binary floats drift (`0.1 + 0.2 != 0.3`).
- `BIGINT` minor units (`$25.50` → `2550`) give exact base-10 arithmetic with zero rounding drift and fast SQL/Go math.

### Q2. Why use append-only `entries` instead of updating a single `accounts.balance` column?
**Short Answer:** Mutating one column erases audit history and invites lost-update bugs.
- Every movement inserts immutable debit + credit rows checked at `COMMIT`; `BEFORE UPDATE OR DELETE` triggers block tampering, so reversing requires posting an offsetting entry.

### Q3. Why is the balance check trigger `DEFERRABLE INITIALLY DEFERRED` instead of immediate?
**Short Answer:** A transaction inserts rows one at a time, so row 1 is temporarily unbalanced until row 2 arrives.
- Deferring validation until `COMMIT` lets Postgres verify the entire transaction atomically (`entry_count > 0` and `SUM(debits) == SUM(credits)` per currency), rejecting bad transactions with SQLSTATE `23514`.

### Q4. Explain `normal_balance`: why do customer wallets use `'credit'` while `settlement`/`holds` use `'debit'`?
**Short Answer:** Customer balances are platform liabilities, while system clearing accounts are asset/contra offsets.
- Customer wallet (`normal_balance = 'credit'`): `credit` adds money, `debit` subtracts money.
- `settlement`/`holds` (`normal_balance = 'debit'`): `debit` adds, `credit` subtracts.
- `account_balances` uses `CASE WHEN e.direction = a.normal_balance THEN e.amount ELSE -e.amount END` so books always sum to zero.

### Q5. How does Postgres stop someone from inserting a `EUR` entry into a `USD` wallet?
**Short Answer:** A composite foreign key `FOREIGN KEY (account_id, currency) REFERENCES accounts(id, currency)`.
- Even if application code makes a bug, Postgres rejects any cross-currency entry immediately before `COMMIT`.

### Q6. Why create 5 separate databases (`wallet`, `auth`, `transfer`, `notification`, `webhook`) on one Postgres container?
**Short Answer:** Enforces database-per-service ownership without needing 5 containers locally.
- Postgres blocks SQL `JOIN`s across logical databases, forcing services to communicate only over gRPC/HTTP/events and letting us split any service onto its own RDS instance later with 1 DSN change.
