# 0030. Workspace rule: only Administrators publish agent tasks

Accepted and implemented 2026-12-28.

## Context

An approval step protects the workflow that contains it (ADR 0029). It did not stop an Editor from building a second workflow that runs the same named agent task without an approval. Fixed shell commands were already safe, because only Administrators may publish them.

## Decision

**Setting.** `workspaces.agent_tasks_admin_only` (migration 00031), off by default so that existing workspaces behave as before. Everyone in the workspace can read it through `GET /api/v1/workspace/policies`; Administrators change it with `PUT` or on the Members page. Each change is audited as `policy.agent_tasks_admin_only_on` or `_off`.

**Publishing.** While it is on, only Administrators may publish a definition that contains an `agent.run` step, whether as a new workflow, an import or a new version. Others get `administrator_required_for_agent_task`. Editors save a draft and an Administrator publishes it. A new workflow has no draft before its first version, so an Editor creates it without the task first and adds the task as a draft.

**Using a version.** Refusing to publish is not enough: versions that Editors published before the setting was on would stay usable. `workflow_versions.admin_published` records whether the publisher was an Administrator at that moment. While the setting is on, Editors and Operators cannot run or activate a version with an agent step that no Administrator published, nor replace the webhook URL of an active one. They can use versions that an Administrator published. The role at the time of publishing counts, not a later promotion or demotion.

The migration cannot know earlier roles, so it marks existing versions by the publisher's present role. Versions of people who have left the workspace count as not published by an Administrator.

**Core.** The node type sets `Reservable`, like `Protected` for approvals. The workflow core does not know about agents.

## Limits

- **Active triggers keep running.** Turning the setting on does not stop a schedule, a Jira trigger or a webhook that is already active, because that could break production automation without warning. The Members page says so. An Administrator has to check these workflows and publish them again, or deactivate them.
- **Only agent steps are covered.** Editors can still publish Jira writes, HTTP requests and other connector actions without an approval.
- **It does not require an approval.** An Administrator may publish an agent task without an approval step, and Editors and Operators may then run that version.
- **Editors can still remove the agent step** from a workflow. They can no longer delete a workflow whose runs reached one (ADR 0032).

## Acceptance

TestAgentTaskPolicy covers the default, who may change the setting and its audit entries, refused and accepted publishing, drafts, versions from before the setting, webhook URLs, active triggers, role changes, other workspaces, turning it off and the migration. A Chrome test turns it on and shows an Editor the reason for a refused publish.
