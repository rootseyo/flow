# 0018. Workspace members, invitations and switching

Accepted 2026-11-29. Extends ADR 0015.

## Context

Every account had exactly one workspace, created when it signed up. Teams could not work in a shared workspace. The
schema already allowed several memberships per account (`workspace_members` keyed by workspace and user), but
sign-in always chose the oldest workspace and nothing added members. Mail delivery is not configured on the hosted
service yet, so invitations cannot depend on email.

## Decision

- **Invitations** (`workspace_invitations`, migration 00014). An Administrator invites an address with a role. The
  link (`/?invite=<token>`, only the hash is stored) is returned once so it can be copied, and emailed when SMTP is
  configured. It lasts 7 days and is used once. A new invitation for the same address replaces the open one. At most
  50 open invitations and 20 new ones per hour per workspace, and 100 members per workspace.
- **The address decides.** Only an account whose verified address equals the invitation's can accept, so a
  forwarded or leaked link is useless to anyone else.
  - A signed-in account accepts explicitly (`POST /api/v1/invitations/accept`); its session moves to the workspace.
  - A new account whose address was invited joins the newest open invitation when its address is verified (email
    link or Google) instead of getting a workspace of its own.
- **Members** (`/api/v1/members`). Everyone sees the members; Administrators change roles and remove members; anyone
  may leave. A workspace keeps at least one enabled Administrator. Roles apply to existing sessions on the next
  request; removal ends the member's sessions for that workspace (sessions reference the membership).
- **Switching.** `GET /api/v1/account/workspaces` lists memberships; `POST /api/v1/auth/workspace` ends the session
  and starts one in another workspace. The UI shows a switcher in the sidebar when there is more than one. Sign-in
  still starts in the oldest workspace.
- **An account without a workspace** (it left or was removed from its last one) gets a new workspace at its next
  sign-in, or joins an open invitation.
- **Account deletion** removes the account's audit actor references. It is still refused while the account shares a
  workspace (`shared_workspace`), and when work it published or ran remains in a workspace it left
  (`account_has_shared_history`), because those records reference the account.

## Consequences

- Account deletion of former members with history needs anonymisation of the account instead of deletion (open).
- Ownership transfer is a role change plus leaving; there is no separate owner concept.
- Triggers activated by a removed member keep running under that member's ID until someone re-activates them.
