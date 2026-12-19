-- name: CreateTransfer :one
INSERT INTO transfers (id, user_id, from_wallet_id, to_wallet_id, amount, currency, description, idempotency_key, state, trace_context)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, 'pending', $9)
ON CONFLICT (user_id, idempotency_key) DO NOTHING
RETURNING *;

-- name: GetTransferByUserAndKey :one
SELECT *
FROM transfers
WHERE user_id = $1 AND idempotency_key = $2;

-- name: GetTransferByIDForUser :one
SELECT *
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
RETURNING *;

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

-- name: InsertRiskDecision :exec
INSERT INTO risk_decisions (transfer_id, decision, reasons)
VALUES ($1, $2, $3);

-- name: TransitionReviewTransfer :one
UPDATE transfers
SET state = $3,
    version = version + 1,
    lease_until = NULL,
    next_attempt_at = now(),
    failure_reason = $4,
    updated_at = now()
WHERE id = $1 AND user_id = $2 AND state = 'in_review'
RETURNING *;

-- name: ListExpiredReviewTransfers :many
SELECT *
FROM transfers
WHERE state = 'in_review'
  AND updated_at < now() - interval '24 hours'
LIMIT 50;

-- name: InsertAuditLog :exec
INSERT INTO audit_log (actor_id, action, target_id, metadata)
VALUES ($1, $2, $3, $4);

-- name: GetTransferByID :one
SELECT * FROM transfers WHERE id = $1;

-- name: TransitionReviewTransferByID :one
UPDATE transfers
SET state = $2,
    version = version + 1,
    lease_until = NULL,
    next_attempt_at = now(),
    failure_reason = $3,
    updated_at = now()
WHERE id = $1 AND state = 'in_review'
RETURNING *;
