# 0020. Linking Google to an account and changing the email address

Accepted 2026-11-29.

## Context

Accounts are never linked automatically (ADR 0015): a Google sign-in whose address belongs to a password account is
refused with `email_in_use`, because a matching address alone must not hand over an account. The owner of a password
account therefore could not start using Google, and nobody could change their email address.

## Decision

**Google is linked from account settings by the signed-in owner.** `POST /api/v1/account/google` (a POST, so the
cross-origin protection applies) creates a pending authorization like a sign-in, with the account's ID in
`sso_logins.link_user_id` (migration 00016), sets the browser binding cookie and returns Google's URL. The callback is
the sign-in callback. The session cookie is `SameSite=Strict` and does not arrive on the redirect from Google; the
binding cookie, which only the browser that started the link holds, ties the callback to the account instead. The link
is made only when:

- the Google address is verified and equal to the account's address (`google_email_mismatch` otherwise), so linking
  adds a sign-in method for the same mailbox and never joins two people;
- the Google subject is not linked to another account (`google_in_use`), and the account has no Google identity yet.

The callback redirects to `/?account=google_linked` or `/?account_error=<code>`, and the page opens account settings.

**Unlinking needs the password**, which also guarantees the account keeps a way to sign in. Google-only accounts set a
password with the reset link first.

**The email address changes when a link sent to the new address is opened.** `POST /api/v1/account/email` takes the
new address and the password. It answers 202 whether or not the address belongs to another account and mails nothing
in that case, so it reveals no accounts. The link (purpose `email_change`, 24 hours, one use, a new request replaces
the previous link) is `GET /api/auth/email`. Opening it changes the address and marks it verified, invalidates reset
links sent to the old address, and tells the old address about the change. Sessions stay. If the address was taken in
the meantime, the change is refused (`email_in_use`). Changing the address does not affect a linked Google identity,
which is matched by subject.

**Without SMTP there is no email change**; the account page says so. Google-only accounts must set a password first,
because nothing else could confirm the request.

## Consequences

- Mail scanners that open links can use an email change link before the user does. The verification link has the
  same property; both change nothing beyond what the requester asked for.
- Linking a Google account with a different address is not possible; such a user changes the BrightFlow address
  first.
- Open invitations addressed to the old address stay; they can be accepted only by an account with that address.
