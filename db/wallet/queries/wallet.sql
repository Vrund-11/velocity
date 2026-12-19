-- name: CreateWalletAccount :one
INSERT INTO accounts (owner_id, name, currency, normal_balance, kind)
VALUES (sqlc.arg(owner_id)::uuid, sqlc.arg(name), sqlc.arg(currency), 'credit', 'wallet')
RETURNING id, owner_id, name, currency, normal_balance, kind, created_at;

-- name: GetWalletByID :one
SELECT id, owner_id, name, currency, normal_balance, kind, created_at
FROM accounts
WHERE id = $1 AND kind = 'wallet';

-- name: LockAccountForUpdate :one
SELECT id, owner_id, name, currency, normal_balance, kind, created_at
FROM accounts
WHERE id = $1
FOR UPDATE;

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
