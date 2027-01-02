-- name: ListAuditLogs :many
SELECT a.id, a.action, a.actor, a.actor_id, a.resource_id, a.detail, a.created_at,
       coalesce(u.name, '')::text AS actor_name,
       coalesce(u.email, '')::text AS actor_email
FROM audit_logs a
LEFT JOIN users u ON u.id = a.actor_id AND u.deleted_at IS NULL
WHERE a.workspace_id = $1
  AND (sqlc.arg(action_prefix)::text = '' OR a.action LIKE sqlc.arg(action_prefix)::text || '%')
  AND (sqlc.arg(has_cursor)::bool = false
       OR (a.created_at, a.id) < (sqlc.arg(cursor_time)::timestamptz, sqlc.arg(cursor_id)::uuid))
ORDER BY a.created_at DESC, a.id DESC
LIMIT sqlc.arg(page_limit)::int;
