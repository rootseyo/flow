# 0001. Run a single binary with PostgreSQL

Accepted for Phase 1.

Use one Go executable with embedded Vite assets and SQL migrations. Compose runs the application and a private PostgreSQL database. Goose owns application migrations and River owns queue migrations. Serialize startup migrations across roles with a dedicated PostgreSQL session advisory lock. Keep runtime credentials out of images and use a persistent volume for database data.

Use an atomic bootstrap transaction to claim a singleton setup record, create the workspace, create its administrator and audit the installation. Store salted Argon2id password hashes and only digests of opaque session tokens. Use River for periodic expired-session cleanup, a real background task available before the workflow engine exists.

Keep workspace membership separate from identity. Introduce connector credentials, Jira setup and workflow creation with their corresponding phases. Expose only working setup steps and runtime roles. Runtime JavaScript, external telemetry and a separate broker are unnecessary.
