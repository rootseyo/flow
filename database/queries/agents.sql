-- name: EnqueueAgentJob :exec
INSERT INTO agent_jobs (workspace_id, execution_id, node_id, agent, task, command, credential_digest)
VALUES ($1, $2, $3, $4, $5, $6, $7)
ON CONFLICT (execution_id, node_id) DO NOTHING;

-- name: EnqueueAgentCommand :one
INSERT INTO agent_jobs (workspace_id, agent, command, credential_digest, requested_by)
VALUES ($1, $2, $3, $4, $5)
RETURNING id;

-- name: PruneAgentCommands :exec
DELETE FROM agent_jobs WHERE id IN (
    SELECT old.id FROM agent_jobs old
    WHERE old.workspace_id = sqlc.arg(workspace_id) AND old.agent = sqlc.arg(agent) AND old.execution_id IS NULL
    ORDER BY old.requested_at DESC, old.id OFFSET 50
);

-- name: AgentJobOutcome :one
SELECT result, output, expires_at <= clock_timestamp() AS expired, (lease IS NOT NULL)::boolean AS claimed
FROM agent_jobs WHERE execution_id = $1 AND node_id = $2 FOR UPDATE;

-- name: ListAgentRuns :many
SELECT id, task, command, output, result, execution_id, requested_at, started_at, finished_at,
       (lease IS NOT NULL)::boolean AS claimed, expires_at <= clock_timestamp() AS expired
FROM agent_jobs WHERE workspace_id = $1 AND agent = $2
ORDER BY requested_at DESC, id LIMIT 20;

-- name: LockAgent :exec
SELECT pg_advisory_xact_lock(hashtextextended('brightflow:agent:' || sqlc.arg(agent)::text, 0));

-- name: ClaimAgentJob :one
UPDATE agent_jobs SET lease = gen_random_uuid(), started_at = clock_timestamp(),
    expires_at = clock_timestamp() + interval '10 minutes 30 seconds'
WHERE id = (
    SELECT job.id
    FROM agent_jobs job JOIN workspaces w ON w.id = job.workspace_id
    LEFT JOIN workflow_executions e ON e.id = job.execution_id
    WHERE job.agent = sqlc.arg(agent) AND job.workspace_id = sqlc.arg(workspace_id)
      AND (job.execution_id IS NULL OR e.status = 'running') AND w.suspended_at IS NULL
      AND (job.task = ANY(sqlc.arg(tasks)::text[]) OR (job.command IS NOT NULL AND sqlc.arg(commands)::boolean))
      AND job.credential_digest IS NOT DISTINCT FROM sqlc.narg(credential_digest)::bytea
      AND job.lease IS NULL AND job.expires_at > clock_timestamp()
      AND NOT EXISTS (
          SELECT 1 FROM agent_jobs active
          WHERE active.agent = job.agent AND active.workspace_id = job.workspace_id
          AND active.lease IS NOT NULL AND active.result IS NULL AND active.expires_at > clock_timestamp()
      )
    ORDER BY job.requested_at, job.id LIMIT 1
    FOR UPDATE OF job SKIP LOCKED
) AND expires_at > clock_timestamp() RETURNING id, task, command, lease;

-- name: CompleteAgentJob :execrows
UPDATE agent_jobs job SET result = sqlc.arg(result), output = sqlc.narg(output),
    finished_at = COALESCE(job.finished_at, clock_timestamp())
WHERE job.id = sqlc.arg(id) AND job.agent = sqlc.arg(agent) AND job.lease = sqlc.arg(lease)
  AND job.workspace_id = sqlc.arg(workspace_id)
  AND (job.task = ANY(sqlc.arg(tasks)::text[]) OR job.command IS NOT NULL)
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
SELECT name, digest, last_seen, platform, architecture, commands, version,
       last_seen > clock_timestamp() - interval '45 seconds' AS online
FROM agent_presence WHERE workspace_id = $1;

-- name: TouchAgentPresence :exec
INSERT INTO agent_presence (workspace_id, name, digest, last_seen, platform, architecture, commands, version)
VALUES ($1, $2, $3, clock_timestamp(), $4, $5, $6, $7)
ON CONFLICT (workspace_id, name) DO UPDATE SET last_seen = excluded.last_seen,
    digest = excluded.digest, platform = excluded.platform, architecture = excluded.architecture,
    commands = excluded.commands, version = excluded.version
WHERE agent_presence.digest <> excluded.digest
   OR agent_presence.platform <> excluded.platform
   OR agent_presence.architecture <> excluded.architecture
   OR agent_presence.commands <> excluded.commands
   OR agent_presence.version <> excluded.version
   OR agent_presence.last_seen < clock_timestamp() - interval '10 seconds';

-- name: AgentCommandPresence :one
SELECT commands, last_seen > clock_timestamp() - interval '45 seconds' AS online
FROM agent_presence WHERE workspace_id = $1 AND name = $2 AND digest = $3;

-- name: DeleteAgentPresence :exec
DELETE FROM agent_presence WHERE workspace_id = $1 AND name = $2;
