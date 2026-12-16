-- name: EnqueueAgentJob :exec
INSERT INTO agent_jobs (workspace_id, execution_id, node_id, agent, label, task, command, credential_digest, approval)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)
ON CONFLICT (execution_id, node_id) DO NOTHING;

-- name: EnqueueAgentCommand :execrows
-- The ID comes from the signed approval, so a run can be approved only once.
INSERT INTO agent_jobs (id, workspace_id, agent, command, credential_digest, requested_by, approval)
VALUES ($1, $2, $3, $4, $5, $6, $7)
ON CONFLICT (id) DO NOTHING;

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
SELECT job.id, job.task, job.command, job.output, job.result, job.execution_id, job.label,
       job.requested_at, job.started_at, job.finished_at,
       (job.lease IS NOT NULL)::boolean AS claimed, job.expires_at <= clock_timestamp() AS expired,
       (job.cancel_requested_at IS NOT NULL)::boolean AS cancel_requested,
       COALESCE(NULLIF(u.name, ''), u.email, '')::text AS requested_by
FROM agent_jobs job LEFT JOIN users u ON u.id = job.requested_by
WHERE job.workspace_id = $1 AND job.agent = $2
ORDER BY job.requested_at DESC, job.id LIMIT 20;

-- name: CancelAgentRun :one
-- A queued run ends at once; a running one is stopped by its agent, which
-- learns of the request when it next reports progress.
UPDATE agent_jobs SET cancel_requested_at = COALESCE(cancel_requested_at, clock_timestamp()),
    result = CASE WHEN lease IS NULL THEN -4 ELSE result END,
    finished_at = CASE WHEN lease IS NULL THEN clock_timestamp() ELSE finished_at END
WHERE workspace_id = $1 AND agent = $2 AND id = $3 AND result IS NULL AND expires_at > clock_timestamp()
RETURNING command, task, execution_id;

-- name: ReportAgentProgress :one
-- An empty report keeps the output; agents send it when nothing changed.
UPDATE agent_jobs job SET output = COALESCE(NULLIF(sqlc.arg(output)::text, ''), job.output)
WHERE job.id = sqlc.arg(id) AND job.agent = sqlc.arg(agent) AND job.lease = sqlc.arg(lease)
  AND job.workspace_id = sqlc.arg(workspace_id)
  AND job.credential_digest IS NOT DISTINCT FROM sqlc.narg(credential_digest)::bytea
  AND job.result IS NULL AND job.expires_at > clock_timestamp()
RETURNING (job.cancel_requested_at IS NOT NULL)::boolean AS cancel;

-- name: LockAgent :exec
SELECT pg_advisory_xact_lock(hashtextextended('brightflow:agent:' || sqlc.arg(agent)::text, 0));

-- name: ClaimAgentJob :one
-- A job names one agent, bound to its credential, or a label that any agent
-- carrying it may claim; claiming binds the job to the claimant.
UPDATE agent_jobs SET lease = gen_random_uuid(), started_at = clock_timestamp(),
    agent = sqlc.arg(agent), credential_digest = sqlc.narg(credential_digest)::bytea,
    expires_at = clock_timestamp() + interval '10 minutes 30 seconds'
WHERE id = (
    SELECT job.id
    FROM agent_jobs job JOIN workspaces w ON w.id = job.workspace_id
    LEFT JOIN workflow_executions e ON e.id = job.execution_id
    WHERE job.workspace_id = sqlc.arg(workspace_id)
      AND ((job.agent = sqlc.arg(agent) AND job.credential_digest IS NOT DISTINCT FROM sqlc.narg(credential_digest)::bytea)
           OR (job.agent IS NULL AND job.label = ANY(sqlc.arg(labels)::text[])))
      AND (job.execution_id IS NULL OR e.status = 'running') AND w.suspended_at IS NULL
      AND (job.task = ANY(sqlc.arg(tasks)::text[]) OR (job.command IS NOT NULL AND sqlc.arg(commands)::boolean))
      AND job.lease IS NULL AND job.result IS NULL AND job.expires_at > clock_timestamp()
      AND NOT EXISTS (
          SELECT 1 FROM agent_jobs active
          WHERE active.agent = sqlc.arg(agent) AND active.workspace_id = job.workspace_id
          AND active.lease IS NOT NULL AND active.result IS NULL AND active.expires_at > clock_timestamp()
      )
    ORDER BY job.requested_at, job.id LIMIT 1
    FOR UPDATE OF job SKIP LOCKED
) AND expires_at > clock_timestamp() RETURNING id, task, command, lease, approval, label;

-- name: CompleteAgentJob :execrows
UPDATE agent_jobs job SET result = sqlc.arg(result), output = sqlc.narg(output),
    finished_at = COALESCE(job.finished_at, clock_timestamp())
WHERE job.id = sqlc.arg(id) AND job.agent = sqlc.arg(agent) AND job.lease = sqlc.arg(lease)
  AND job.workspace_id = sqlc.arg(workspace_id)
  AND (job.task = ANY(sqlc.arg(tasks)::text[]) OR job.command IS NOT NULL)
  AND job.credential_digest IS NOT DISTINCT FROM sqlc.narg(credential_digest)::bytea
  AND ((job.result IS NULL AND job.expires_at > clock_timestamp()) OR job.result = sqlc.arg(result));

-- name: RegisterAgent :execrows
-- A registration holds either a token hash or a one-hour enrollment code hash.
INSERT INTO agent_registrations (workspace_id, name, digest, enrollment_digest, enrollment_expires_at, tasks, labels)
SELECT sqlc.arg(workspace_id)::uuid, sqlc.arg(name), sqlc.narg(digest)::bytea, sqlc.narg(enrollment_digest)::bytea,
       CASE WHEN sqlc.narg(enrollment_digest)::bytea IS NULL THEN NULL ELSE clock_timestamp() + interval '1 hour' END,
       sqlc.arg(tasks)::text[], sqlc.arg(labels)::text[]
WHERE (SELECT count(*) FROM agent_registrations WHERE workspace_id = sqlc.arg(workspace_id)) < 25
ON CONFLICT DO NOTHING;

-- name: ReissueAgentEnrollment :execrows
-- The current credential keeps working until the new code is used.
UPDATE agent_registrations SET enrollment_digest = $3, enrollment_expires_at = clock_timestamp() + interval '1 hour'
WHERE workspace_id = $1 AND name = $2;

-- name: SetAgentLabels :execrows
UPDATE agent_registrations SET labels = $3 WHERE workspace_id = $1 AND name = $2;

-- name: SetAgentTasks :execrows
-- The named tasks workflows and the console may ask the agent to run; the
-- agent maps each name to a command in its own configuration.
UPDATE agent_registrations SET tasks = $3 WHERE workspace_id = $1 AND name = $2;

-- name: EnrollAgent :one
-- Exchanges an unexpired enrollment code, once, for the agent's public key
-- (digest is its SHA-256 key ID).
UPDATE agent_registrations a SET digest = sqlc.arg(digest), public_key = sqlc.arg(public_key),
    enrollment_digest = NULL, enrollment_expires_at = NULL
FROM workspaces w
WHERE w.id = a.workspace_id AND w.suspended_at IS NULL
  AND a.enrollment_digest = sqlc.arg(enrollment_digest) AND a.name = sqlc.arg(name)
  AND a.enrollment_expires_at > clock_timestamp()
RETURNING a.workspace_id;

-- name: EnrollmentPending :one
SELECT a.workspace_id FROM agent_registrations a JOIN workspaces w ON w.id = a.workspace_id
WHERE a.enrollment_digest = $1 AND a.name = $2 AND a.enrollment_expires_at > clock_timestamp()
  AND w.suspended_at IS NULL;

-- name: CountAgentsWithLabel :one
SELECT count(*) FROM agent_registrations WHERE workspace_id = $1 AND sqlc.arg(label)::text = ANY(labels);

-- name: AuditAgent :exec
INSERT INTO audit_logs (workspace_id, actor_id, action, detail) VALUES ($1, $2, $3, $4);

-- name: RevokeAgent :execrows
DELETE FROM agent_registrations WHERE workspace_id = $1 AND name = $2;

-- name: RegisteredAgent :one
SELECT digest, tasks, labels FROM agent_registrations WHERE workspace_id = $1 AND name = $2;

-- name: AuthenticateAgent :one
SELECT a.workspace_id, a.tasks, a.labels, a.public_key FROM agent_registrations a
JOIN workspaces w ON w.id = a.workspace_id
WHERE a.digest = $1 AND a.name = $2 AND w.suspended_at IS NULL
FOR SHARE OF a;

-- name: ListRegisteredAgents :many
SELECT name, digest, tasks, labels, created_at,
       COALESCE(enrollment_expires_at > clock_timestamp(), false)::boolean AS enrollment_open
FROM agent_registrations WHERE workspace_id = $1 ORDER BY name;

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

-- name: UseAgentNonce :execrows
INSERT INTO agent_nonces (digest, nonce, expires_at) VALUES ($1, $2, $3) ON CONFLICT DO NOTHING;

-- name: PruneAgentNonces :exec
DELETE FROM agent_nonces WHERE expires_at < clock_timestamp();

-- name: ListAgentSigners :many
SELECT s.id, s.name, s.credential_id, s.public_key, s.created_at, s.user_id,
       COALESCE(NULLIF(u.name, ''), u.email, '')::text AS owner
FROM agent_signers s LEFT JOIN users u ON u.id = s.user_id
WHERE s.workspace_id = $1 ORDER BY s.created_at, s.id;

-- name: AddAgentSigner :one
INSERT INTO agent_signers (workspace_id, user_id, name, credential_id, public_key)
SELECT sqlc.arg(workspace_id)::uuid, sqlc.arg(user_id), sqlc.arg(name), sqlc.arg(credential_id), sqlc.arg(public_key)
WHERE (SELECT count(*) FROM agent_signers WHERE workspace_id = sqlc.arg(workspace_id)) < 20
ON CONFLICT DO NOTHING
RETURNING id;

-- name: DeleteAgentSigner :execrows
DELETE FROM agent_signers WHERE workspace_id = $1 AND id = $2;
