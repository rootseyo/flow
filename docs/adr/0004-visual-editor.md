# 0004. Edit workflows visually with shared drafts and stream execution progress

Accepted for the Phase 4 editor.

The editor uses React Flow (`@xyflow/react` 12, MIT) and is loaded on demand, so the sign-in and overview screens do not download it. The canvas edits the same `schemaVersion: 1` JSON document the engine executes. Node positions are stored separately as layout metadata (`{"nodes": {"<id>": {"x": …, "y": …}}}`). Layout changes never alter execution, and the workflow schema stays free of presentation fields. Every published version stores its layout, so reopening a version restores its arrangement.

Node configuration forms are generated from the registry. `GET /api/v1/workflow-schema` returns the JSON Schema and each node type's configuration pointer and branches. The browser renders fields from that schema, including required markers, limits and defaults. Adding a node type on the server therefore needs only translations for its labels. Condition branches are separate source handles. Every connection can also be created, removed and labelled from the inspector without dragging, which keeps the editor usable from the keyboard.

Each workflow has one shared draft with an optimistic revision. Drafts may be invalid. Saving returns the server's validation message, so incomplete work can be kept. Publishing still validates fully, uses the latest version as its base and removes the draft only when the draft revision is unchanged. A concurrent save or publish is reported as a conflict with a reload action rather than overwritten. The browser warns before it unloads unsaved changes.

Execution progress uses Server-Sent Events at `GET /api/v1/executions/{id}/events`. The stream sends the current snapshot immediately, then each new node result, and closes after a terminal state. The server polls the execution every 300 ms. This keeps the stream correct when workers run in a different process and avoids a dedicated LISTEN connection per web server. Streams are capped at 32 per process, send heartbeats, extend the write deadline per event and end after 10 minutes. A reconnecting browser receives a fresh snapshot. LISTEN/NOTIFY can replace polling later without changing the event contract.

Roles: every signed-in member can view workflows and executions. Administrators and Editors can save drafts and publish. Administrators, Editors and Operators can run published versions. Runs always use a published version, never the unsaved draft.
