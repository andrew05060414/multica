-- name: CreatePersonalAccessToken :one
INSERT INTO personal_access_token (user_id, name, token_hash, token_prefix, expires_at, scopes, workspace_id)
VALUES ($1, $2, $3, $4, $5, $6, $7)
RETURNING *;

-- name: GetPersonalAccessTokenByHash :one
SELECT * FROM personal_access_token
WHERE token_hash = $1
  AND revoked = FALSE
  AND (expires_at IS NULL OR expires_at > now());

-- name: ListPersonalAccessTokensByUser :many
SELECT * FROM personal_access_token
WHERE user_id = $1
  AND revoked = FALSE
ORDER BY created_at DESC;

-- name: RevokePersonalAccessToken :one
UPDATE personal_access_token
SET revoked = TRUE
WHERE id = $1 AND user_id = $2
RETURNING token_hash;

-- name: UpdatePersonalAccessTokenLastUsed :exec
UPDATE personal_access_token
SET last_used_at = now()
WHERE id = $1;

-- name: ExtendPersonalAccessTokenExpiry :one
-- In-place renew: only bumps expires_at when the token is still valid
-- (not revoked, not already expired) AND the existing expires_at is
-- still inside the renewal threshold ($3, e.g. now + 7d). Phrasing the
-- CAS this way — "is the row still renewable?" rather than "is the
-- requested new expiry larger than the current one?" — makes concurrent
-- renews idempotent: once writer A bumps expires_at past the threshold,
-- writer B's UPDATE matches zero rows (sqlc :one returns pgx.ErrNoRows,
-- which the caller treats as "already renewed"). A naive `expires_at <
-- $2` would still match because two callers race-computing
-- `$2 = now + 90d` produce strictly-different values and the second
-- one's $2 is always greater than the row A just wrote.
UPDATE personal_access_token
SET expires_at = sqlc.arg(new_expires_at)
WHERE id = sqlc.arg(id)
  AND revoked = FALSE
  AND expires_at IS NOT NULL
  AND expires_at > now()
  AND expires_at <= sqlc.arg(renew_threshold_at)
RETURNING expires_at;

-- name: CreateAssociateAccessKey :one
-- A key an owner or admin mints for an associate: owned by the associate's
-- user, bound to one workspace, MCP scopes only, and marked with who issued it.
INSERT INTO personal_access_token (user_id, name, token_hash, token_prefix, scopes, workspace_id, issued_by)
VALUES ($1, $2, $3, $4, $5, $6, $7)
RETURNING *;

-- name: ListAssociateAccessKeys :many
SELECT
    t.*,
    COALESCE(u.name, '') AS issued_by_name
FROM personal_access_token t
LEFT JOIN "user" u ON u.id = t.issued_by
WHERE t.user_id = $1
  AND t.workspace_id = $2
  AND t.issued_by IS NOT NULL
  AND t.revoked = FALSE
ORDER BY t.created_at DESC;

-- name: RevokeAssociateAccessKey :one
UPDATE personal_access_token
SET revoked = TRUE
WHERE id = $1
  AND user_id = $2
  AND workspace_id = $3
  AND issued_by IS NOT NULL
  AND revoked = FALSE
RETURNING token_hash;

-- name: RevokeAssociateAccessKeysForMember :many
-- Run when an associate leaves a workspace, so a later re-add does not
-- bring its old keys back to life.
UPDATE personal_access_token
SET revoked = TRUE
WHERE user_id = $1
  AND workspace_id = $2
  AND issued_by IS NOT NULL
  AND revoked = FALSE
RETURNING token_hash;
