-- name: CreateUser :one
INSERT INTO users (email, password_hash)
VALUES ($1, $2)
RETURNING id, email::text AS email, password_hash, roles, created_at;

-- name: GetUserByEmail :one
SELECT id, email::text AS email, password_hash, roles, created_at
FROM users
WHERE email = $1;

-- name: GetUserByID :one
SELECT id, email::text AS email, password_hash, roles, created_at
FROM users
WHERE id = $1;

-- name: InsertRefreshToken :one
INSERT INTO refresh_tokens (user_id, token_hash, family_id, parent_id, expires_at)
VALUES ($1, $2, $3, $4, $5)
RETURNING id, user_id, token_hash, family_id, parent_id, rotated_at, revoked_at, expires_at, created_at;

-- name: GetRefreshTokenByHashForUpdate :one
SELECT id, user_id, token_hash, family_id, parent_id, rotated_at, revoked_at, expires_at, created_at
FROM refresh_tokens
WHERE token_hash = $1
FOR UPDATE;

-- name: MarkRefreshTokenRotated :exec
UPDATE refresh_tokens
SET rotated_at = now()
WHERE id = $1;

-- name: RevokeRefreshFamily :exec
UPDATE refresh_tokens
SET revoked_at = now()
WHERE family_id = $1 AND revoked_at IS NULL;
