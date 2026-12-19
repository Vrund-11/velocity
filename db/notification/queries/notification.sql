-- name: ClaimNotification :execrows
INSERT INTO notifications (event_id, user_id, channel)
VALUES ($1, $2, $3)
ON CONFLICT (event_id) DO NOTHING;

-- name: InsertDeadLetter :one
INSERT INTO dead_letters (stream, subject, event_id, payload, error)
VALUES ($1, $2, $3, $4, $5)
RETURNING id, stream, subject, event_id, payload, error, created_at;

-- name: ListDeadLetters :many
SELECT id, stream, subject, event_id, payload, error, created_at
FROM dead_letters
ORDER BY id ASC
LIMIT $1;

-- name: DeleteDeadLetter :exec
DELETE FROM dead_letters
WHERE id = $1;
