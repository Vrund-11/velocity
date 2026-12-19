-- name: CreateWalletAccount :one
INSERT INTO accounts (owner_id, name, currency, normal_balance, kind)
VALUES (sqlc.arg(owner_id)::uuid, sqlc.arg(name), sqlc.arg(currency), 'credit', 'wallet')
RETURNING id, owner_id, name, currency, normal_balance, kind, created_at;

-- name: GetWalletByID :one
SELECT id, owner_id, name, currency, normal_balance, kind, created_at
FROM accounts
WHERE id = $1 AND kind = 'wallet';

-- name: LockAccountForUpdate :one
SELECT id, owner_id, name, currency, normal_balance, kind, frozen, created_at
FROM accounts
WHERE id = $1
FOR UPDATE;

-- name: CreateHold :one
INSERT INTO holds (id, wallet_id, amount, currency, status)
VALUES ($1, $2, $3, $4, 'held')
RETURNING id, wallet_id, amount, currency, status, created_at, settled_at;

-- name: GetHoldByIDForUpdate :one
SELECT id, wallet_id, amount, currency, status, created_at, settled_at
FROM holds
WHERE id = $1
FOR UPDATE;

-- name: MarkHoldCaptured :one
UPDATE holds
SET status = 'captured', settled_at = now()
WHERE id = $1
RETURNING id, wallet_id, amount, currency, status, created_at, settled_at;

-- name: MarkHoldReleased :one
UPDATE holds
SET status = 'released', settled_at = now()
WHERE id = $1
RETURNING id, wallet_id, amount, currency, status, created_at, settled_at;

-- name: GetSystemAccountByNameCurrency :one
SELECT id, owner_id, name, currency, normal_balance, kind, created_at
FROM accounts
WHERE name = $1 AND currency = $2 AND kind = 'system';

-- name: GetWalletBalance :one
SELECT ab.account_id, ab.currency, ab.balance
FROM account_balances ab
JOIN accounts a ON a.id = ab.account_id
WHERE ab.account_id = $1 AND a.kind = 'wallet';

-- name: CreateTransaction :one
INSERT INTO transactions (description)
VALUES ($1)
RETURNING id, description, created_at;

-- name: InsertEntry :one
INSERT INTO entries (transaction_id, account_id, direction, amount, currency)
VALUES ($1, $2, $3, $4, $5)
RETURNING id, transaction_id, account_id, direction, amount, currency, created_at;

-- name: ListWalletEntriesKeyset :many
SELECT e.id, e.transaction_id, e.direction, e.amount, e.currency, e.created_at
FROM entries e
JOIN accounts a ON a.id = e.account_id
WHERE e.account_id = $1
  AND a.kind = 'wallet'
  AND (sqlc.arg(cursor_id)::bigint = 0 OR e.id < sqlc.arg(cursor_id)::bigint)
ORDER BY e.id DESC
LIMIT $2;

-- name: GetFXRate :one
SELECT base_currency, quote_currency, rate_scaled, updated_at
FROM fx_rates
WHERE base_currency = $1 AND quote_currency = $2;

-- name: CreateFXQuote :one
INSERT INTO fx_quotes (id, user_id, from_currency, to_currency, rate_scaled, fee_bps, expires_at)
VALUES ($1, $2, $3, $4, $5, $6, now() + interval '30 seconds')
RETURNING id, user_id, from_currency, to_currency, rate_scaled, fee_bps, expires_at, used_at;

-- name: GetFXQuoteForUpdate :one
SELECT id, user_id, from_currency, to_currency, rate_scaled, fee_bps, expires_at, used_at, (expires_at > now()) AS valid_now
FROM fx_quotes
WHERE id = $1
FOR UPDATE;

-- name: MarkFXQuoteUsed :exec
UPDATE fx_quotes
SET used_at = now()
WHERE id = $1;

-- name: ListEntriesForStatement :many
SELECT e.id, e.transaction_id, t.description, e.direction, e.amount, e.currency, e.created_at
FROM entries e
JOIN transactions t ON t.id = e.transaction_id
JOIN accounts a ON a.id = e.account_id
WHERE e.account_id = $1
  AND a.kind = 'wallet'
  AND e.created_at >= sqlc.arg(from_at)::timestamptz
  AND e.created_at <= sqlc.arg(to_at)::timestamptz
ORDER BY e.id ASC;

-- name: InsertAuditLog :exec
INSERT INTO audit_log (actor_id, action, target_id, metadata)
VALUES ($1, $2, $3, $4);
