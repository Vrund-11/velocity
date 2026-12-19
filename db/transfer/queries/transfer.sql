-- name: CreateTransfer :one
INSERT INTO transfers (id, user_id, from_wallet_id, to_wallet_id, amount, currency, description, idempotency_key, state)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, 'pending')
ON CONFLICT (user_id, idempotency_key) DO NOTHING
RETURNING id, user_id, from_wallet_id, to_wallet_id, amount, currency, description, idempotency_key, state, version, next_attempt_at, lease_until, failure_reason, created_at, updated_at;

-- name: GetTransferByUserAndKey :one
SELECT id, user_id, from_wallet_id, to_wallet_id, amount, currency, description, idempotency_key, state, version, next_attempt_at, lease_until, failure_reason, created_at, updated_at
FROM transfers
WHERE user_id = $1 AND idempotency_key = $2;

-- name: GetTransferByIDForUser :one
SELECT id, user_id, from_wallet_id, to_wallet_id, amount, currency, description, idempotency_key, state, version, next_attempt_at, lease_until, failure_reason, created_at, updated_at
FROM transfers
WHERE id = $1 AND user_id = $2;

-- name: ClaimDueTransfer :one
UPDATE transfers
SET lease_until = now() + interval '15 seconds',
    updated_at = now()
WHERE id = (
    SELECT t.id
    FROM transfers t
    WHERE t.state IN ('pending', 'funds_held', 'compensating')
      AND t.next_attempt_at <= now()
      AND (t.lease_until IS NULL OR t.lease_until < now())
    ORDER BY t.next_attempt_at ASC
    FOR UPDATE SKIP LOCKED
    LIMIT 1
)
RETURNING id, user_id, from_wallet_id, to_wallet_id, amount, currency, description, idempotency_key, state, version, next_attempt_at, lease_until, failure_reason, created_at, updated_at;

-- name: AdvanceTransferState :one
UPDATE transfers
SET state = $3,
    version = version + 1,
    lease_until = NULL,
    next_attempt_at = now(),
    failure_reason = $4,
    updated_at = now()
WHERE id = $1 AND version = $2
RETURNING id, state, version;

-- name: RescheduleTransfer :exec
UPDATE transfers
SET version = version + 1,
    lease_until = NULL,
    next_attempt_at = $3,
    failure_reason = $4,
    updated_at = now()
WHERE id = $1 AND version = $2;

-- name: InsertTransferStep :exec
INSERT INTO transfer_steps (transfer_id, step, status, error)
VALUES ($1, $2, $3, $4);
