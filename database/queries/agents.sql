-- name: EnqueueAgentJob :exec
INSERT INTO agent_jobs (execution_id, node_id, agent, task, credential_digest)
VALUES ($1, $2, $3, $4, $5)
ON CONFLICT (execution_id, node_id) DO NOTHING;

-- name: AgentJobOutcome :one
SELECT result, expires_at <= clock_timestamp() AS expired, (lease IS NOT NULL)::boolean AS claimed
FROM agent_jobs WHERE execution_id = $1 AND node_id = $2 FOR UPDATE;

-- name: LockAgent :exec
SELECT pg_advisory_xact_lock(hashtextextended('brightflow:agent:' || sqlc.arg(agent)::text, 0));

-- name: ClaimAgentJob :one
UPDATE agent_jobs SET lease = gen_random_uuid(), expires_at = clock_timestamp() + interval '10 minutes 30 seconds'
WHERE id = (
    SELECT job.id
    FROM agent_jobs job JOIN workflow_executions e ON e.id = job.execution_id
    JOIN workspaces w ON w.id = e.workspace_id
    WHERE job.agent = sqlc.arg(agent) AND e.workspace_id = sqlc.arg(workspace_id)
      AND e.status = 'running' AND w.suspended_at IS NULL AND job.task = ANY(sqlc.arg(tasks)::text[])
      AND job.credential_digest IS NOT DISTINCT FROM sqlc.narg(credential_digest)::bytea
      AND job.lease IS NULL AND job.expires_at > clock_timestamp()
      AND NOT EXISTS (
          SELECT 1 FROM agent_jobs active JOIN workflow_executions active_execution ON active_execution.id = active.execution_id
          WHERE active.agent = job.agent AND active_execution.workspace_id = e.workspace_id
          AND active.lease IS NOT NULL AND active.result IS NULL AND active.expires_at > clock_timestamp()
      )
    ORDER BY job.requested_at, job.id LIMIT 1
    FOR UPDATE OF job SKIP LOCKED
) AND expires_at > clock_timestamp() RETURNING id, task, lease;

-- name: CompleteAgentJob :execrows
UPDATE agent_jobs job SET result = sqlc.arg(result)
FROM workflow_executions e
WHERE job.id = sqlc.arg(id) AND job.agent = sqlc.arg(agent) AND job.lease = sqlc.arg(lease)
  AND e.id = job.execution_id AND e.workspace_id = sqlc.arg(workspace_id)
  AND job.task = ANY(sqlc.arg(tasks)::text[])
  AND job.credential_digest IS NOT DISTINCT FROM sqlc.narg(credential_digest)::bytea
  AND ((job.result IS NULL AND job.expires_at > clock_timestamp()) OR job.result = sqlc.arg(result));

-- name: RegisterAgent :execrows
INSERT INTO agent_registrations (workspace_id, name, digest, tasks)
SELECT sqlc.arg(workspace_id)::uuid, sqlc.arg(name), sqlc.arg(digest), sqlc.arg(tasks)
WHERE (SELECT count(*) FROM agent_registrations WHERE workspace_id = sqlc.arg(workspace_id)) < 25
ON CONFLICT DO NOTHING;

-- name: RevokeAgent :execrows
DELETE FROM agent_registrations WHERE workspace_id = $1 AND name = $2;

-- name: RegisteredAgent :one
SELECT digest, tasks FROM agent_registrations WHERE workspace_id = $1 AND name = $2;

-- name: AuthenticateAgent :one
SELECT a.workspace_id, a.tasks FROM agent_registrations a
JOIN workspaces w ON w.id = a.workspace_id
WHERE a.digest = $1 AND a.name = $2 AND w.suspended_at IS NULL
FOR SHARE OF a;

-- name: ListRegisteredAgents :many
SELECT name, digest, tasks FROM agent_registrations WHERE workspace_id = $1 ORDER BY name;

-- name: ListAgentPresence :many
SELECT name, digest, last_seen, platform, architecture,
       last_seen > clock_timestamp() - interval '45 seconds' AS online
FROM agent_presence WHERE workspace_id = $1;

-- name: TouchAgentPresence :exec
INSERT INTO agent_presence (workspace_id, name, digest, last_seen, platform, architecture)
VALUES ($1, $2, $3, clock_timestamp(), $4, $5)
ON CONFLICT (workspace_id, name) DO UPDATE SET last_seen = excluded.last_seen,
    digest = excluded.digest, platform = excluded.platform, architecture = excluded.architecture
WHERE agent_presence.digest <> excluded.digest
   OR agent_presence.platform <> excluded.platform
   OR agent_presence.architecture <> excluded.architecture
   OR agent_presence.last_seen < clock_timestamp() - interval '10 seconds';

-- name: DeleteAgentPresence :exec
DELETE FROM agent_presence WHERE workspace_id = $1 AND name = $2;
