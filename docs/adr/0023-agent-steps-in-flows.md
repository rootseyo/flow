# 0023. Agent steps in flows

Accepted 2026-12-07.

## Context

BrightFlow runs flows in a hosted workspace or a self-hosted installation. Some steps need to run a task on a machine managed by the workspace. The machine can reach BrightFlow over outbound HTTPS.

## Decision

Keep `agent.run` as a node extension. A flow uses its regular trigger and can combine agent steps with conditions and connector actions. The new workflow form offers a connected named task after the manual, schedule and Jira starters. The editor uses the same node type for existing workflows.

The versioned definition stores the agent target and task name. The server binds assignments and results to the workspace. The agent claims the assignment over HTTPS and reports the result. PostgreSQL stores the assignment while the workflow waits and River resumes execution.

The Agents page manages enrollment and machine availability. Named tasks use the operator's task configuration. Fixed shell commands follow the existing administrator approval and host consent rules.

## Consequences

Agent jobs share the workflow lifecycle and execution history. Runtime availability depends on the workspace's agents and their configured tasks. Installation and credentials are managed separately from the flow definition. The workflow core stays independent of agent and connector packages.
