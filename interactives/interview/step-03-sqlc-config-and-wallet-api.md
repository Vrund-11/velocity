# Step 3 Interview Q&As — `sqlc` + `pgx`, Platform Packages & Wallet API

Back to [Step 3 Spec](../../docs/step-03-sqlc-config-and-wallet-api.md) · [Current Position](../position/README.md) · [Step 3 Position](../position/step-03-sqlc-config-and-wallet-api.md)

---

### Q1. Why choose `sqlc` + `pgx/v5` instead of an ORM like GORM?
**Short Answer:** `sqlc` compiles real `.sql` files at build time into type-safe Go with zero reflection.
- ORMs hide generated SQL behind runtime reflection and easily trigger hidden N+1 queries.
- With `sqlc`, SQL typos fail during `make generate`, and we keep full control over explicit Postgres locks and transactions (`InTx`).

### Q2. Why use keyset pagination (`WHERE id < $cursor`) instead of `LIMIT/OFFSET` on ledger entries?
**Short Answer:** `OFFSET` slows down on deep pages and shifts items when new rows arrive.
- `OFFSET 10000` still scans and discards 10,000 rows; keyset seeks directly on the `id` primary key index in `O(log N)`.
- If a new deposit inserts while a user is reading page 1, `next_cursor` still points cleanly to the exact prior entry without duplicating row #1 on page 2.

### Q3. Why wrap JSON decoding with `MaxBytesReader`, `DisallowUnknownFields`, and a trailing-token check?
**Short Answer:** Protects RAM and rejects ambiguous/smuggled payloads early.
- `http.MaxBytesReader(w, r.Body, 1<<20)` caps requests at `1MB` (`413 Payload Too Large`) so giant bodies cannot exhaust memory.
- `DisallowUnknownFields()` + checking a second `dec.Decode` returns `io.EOF` rejects accidental typos and `{a}{b}` request smuggling (`400 Bad Request`).

### Q4. Why have a typed `apperr.Error` package separate from `httpx`?
**Short Answer:** Keeps HTTP concerns out of business logic while hiding internal errors from callers.
- Services return `apperr.NotFound`, `Conflict`, or `Validation` cleanly; `httpx.Error` maps them to `404`/`409`/`422` JSON envelopes with `request_id`.
- Unexpected SQL/DB errors return a generic `500 internal_error` to clients while logging the real cause server-side.

### Q5. Why return `404 Not Found` if someone requests the `settlement` system UUID via `GET /v1/wallets/{id}`?
**Short Answer:** Never expose internal house accounts or let callers enumerate system UUIDs.
- Queries filter strictly with `AND kind = 'wallet'`, treating any `system` account (`settlement`) as non-existent on public wallet endpoints.

### Q6. Why should `/healthz` stay DB-free while `/readyz` pings Postgres?
**Short Answer:** Prevents cascading Kubernetes pod restarts during temporary DB blips.
- Liveness (`/healthz`) only proves the HTTP process is alive; readiness (`/readyz`) checks Postgres connectivity so load balancers stop routing traffic without killing the pod.
