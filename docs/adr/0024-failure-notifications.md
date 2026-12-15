# 0024. Failure email notifications

Accepted 2026-12-15.

A failed run was visible only on the Overview card and the Executions page, so an automation could stop working without anyone noticing. Administrators now receive an email digest when executions fail.

**Collection.** A periodic River job (`notify.failures`, every five minutes, only when the installation has a mailer: SMTP or Resend) scans `workflow_executions` with `status = 'failed'`. Every failure path ends there (a failed node, a failed action or agent step, an interrupted job), so nothing in the workflow worker had to change. Failures are read up to a cutoff one minute in the past, because a transaction can stamp `finished_at` before it commits; a cursor that passed the stamp would otherwise skip the failure. A partial index on `finished_at` for failed rows keeps the scan cheap.

**Cursor and settings.** `workspace_notifications` (migration 00025) holds `failure_email` (default on), `failures_reported_until` and `last_sent_at`. A workspace without a row uses the defaults and reads the last hour on its first scan. The row is locked with `FOR UPDATE SKIP LOCKED`, so two processes never send the same digest. The cursor advances only after at least one recipient accepted the email; when every send fails it stays put and the next run tries again. The job never asks River to retry, so a mail outage does not pile up jobs. The cursor never moves backwards. Turning alerts back on moves it to the present, so failures from while they were off are not reported.

**Recipients and content.** Administrators of the workspace with a verified address who are neither disabled nor deleted. Suspended workspaces get nothing. One bilingual (Korean and English) email per workspace and run lists up to ten failures, newest first: workflow name, time in the workspace time zone, error code and a link to `/executions/{id}`, followed by a count of the rest and a link to the setting on `/members`. Names are reduced to one line. The email contains no node input or output.

**API and UI.** `GET /api/v1/workspace/notifications` returns `failureEmail`, `emailAvailable` (false without a mailer) and `lastSentAt`. `PUT` (Administrators only) changes `failureEmail` and writes `notifications.failure_email_on` or `_off` to the audit log. The Members page shows the setting to Administrators.

**Not done.** Per-user opt-out and other roles as recipients; per-workflow settings; channels other than email (Slack, webhooks); alerts for unhealthy connections or late polling streams; operator alerts for the installation (OpenTelemetry, P3.4).
