-- name: CleanLoginCodes :exec
DELETE FROM login_codes WHERE expires_at < now() - interval '1 hour';

-- name: RecentLoginCodes :one
SELECT count(*) FROM login_codes WHERE user_id = $1 AND created_at > $2;

-- name: CreateLoginCode :exec
INSERT INTO login_codes (challenge_hash, user_id, workspace_id, code_hash, expires_at) VALUES ($1, $2, $3, $4, $5);

-- name: LockLoginCode :one
SELECT c.user_id, c.workspace_id, c.code_hash, c.attempts, c.expires_at > now() AS valid
FROM login_codes c JOIN users u ON u.id = c.user_id
WHERE c.challenge_hash = $1 AND u.disabled_at IS NULL
FOR UPDATE OF c;

-- name: FailLoginCode :exec
UPDATE login_codes SET attempts = attempts + 1 WHERE challenge_hash = $1;

-- name: DeleteLoginCode :exec
DELETE FROM login_codes WHERE challenge_hash = $1;
