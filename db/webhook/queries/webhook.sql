-- name: CreateWebhookEndpoint :one
INSERT INTO webhook_endpoints (id, user_id, url, secret, events)
VALUES ($1, $2, $3, $4, $5)
RETURNING *;

-- name: GetWebhookEndpointByIDForUser :one
SELECT * FROM webhook_endpoints
WHERE id = $1 AND user_id = $2;

-- name: ListEnabledEndpointsForUserEvent :many
SELECT * FROM webhook_endpoints
WHERE user_id = $1 AND enabled = true AND sqlc.arg(event_type)::text = ANY(events);

-- name: InsertWebhookDelivery :exec
INSERT INTO webhook_deliveries (id, endpoint_id, event_id, event_type, payload, status)
VALUES ($1, $2, $3, $4, $5, 'pending')
ON CONFLICT (endpoint_id, event_id) DO NOTHING;

-- name: ListDeliveriesByEndpoint :many
SELECT d.*
FROM webhook_deliveries d
JOIN webhook_endpoints e ON e.id = d.endpoint_id
WHERE d.endpoint_id = $1 AND e.user_id = $2
ORDER BY d.created_at DESC
LIMIT 50;

-- name: ReplayDeliveryForUser :one
UPDATE webhook_deliveries d
SET status = 'pending',
    attempts = 0,
    next_attempt_at = now(),
    lease_until = NULL,
    last_error = NULL
FROM webhook_endpoints e
WHERE d.id = $1 AND e.id = d.endpoint_id AND e.user_id = $2
RETURNING d.*;

-- name: ClaimDueDelivery :one
UPDATE webhook_deliveries
SET lease_until = now() + interval '15 seconds'
WHERE id = (
    SELECT d.id
    FROM webhook_deliveries d
    WHERE d.status = 'pending'
      AND d.next_attempt_at <= now()
      AND (d.lease_until IS NULL OR d.lease_until < now())
    ORDER BY d.next_attempt_at ASC
    FOR UPDATE SKIP LOCKED
    LIMIT 1
)
RETURNING *;

-- name: GetEndpointByID :one
SELECT * FROM webhook_endpoints WHERE id = $1;

-- name: MarkDeliveryDelivered :exec
UPDATE webhook_deliveries
SET status = 'delivered',
    attempts = attempts + 1,
    last_status = $2,
    last_error = NULL,
    lease_until = NULL
WHERE id = $1;

-- name: MarkDeliveryRetry :exec
UPDATE webhook_deliveries
SET status = $2,
    attempts = attempts + 1,
    next_attempt_at = $3,
    last_status = $4,
    last_error = $5,
    lease_until = NULL
WHERE id = $1;
