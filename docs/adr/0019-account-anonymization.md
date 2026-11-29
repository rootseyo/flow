# 0019. Anonymise accounts that cannot be deleted

Accepted 2026-11-29.

## Context

With members (ADR 0018), an account can publish workflow versions, request executions and activate triggers in a
workspace and then leave it. Those rows reference `users(id)` without a cascade, because they are the other
workspace's history. Deleting such an account failed on the foreign keys, so deletion was refused with
`account_has_shared_history`. A user who asks to delete their account must be able to do so (privacy policy section 6).

## Decision

**Account deletion deletes the row when nothing references it, and anonymises it otherwise.** The delete runs in a
savepoint inside the deletion transaction; on a foreign-key violation the savepoint is rolled back and the account is
anonymised in the same transaction. The steps before it are unchanged: the password or typed email is confirmed,
workspaces the account shares are refused (`shared_workspace`), workspaces it is alone in are deleted with their data,
and audit entries lose the actor.

**Anonymisation removes everything personal and everything that could sign in** (migration 00015):

- email becomes `deleted-<id>@deleted.invalid` (unique, reserved TLD), so the address is free for a new sign-up or
  invitation;
- name, password hash, verification and last sign-in time are cleared, `disabled_at` and `deleted_at` are set;
- Google identities, email links and pending connection authorizations are deleted, as the cascade would have done.

The account has no membership left, so its sessions are already gone. The UUID remains on the other workspace's
versions, executions and triggers; no screen shows who published a version, so nothing displays the anonymised row.

## Consequences

- Triggers the account activated in another workspace keep running under its UUID, as for a removed member (ADR 0018).
- Operator user counts leave anonymised rows out, and the operator cannot re-enable them.
- The privacy policy already promises deletion of the account's personal data; the legal review should confirm that
  keeping the pseudonymous UUID in another workspace's history is covered.
