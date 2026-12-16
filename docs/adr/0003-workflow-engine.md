# 0003. Execute immutable workflow versions with per-node checkpoints

Accepted for the Phase 3 engine.

Workflows are JSON documents validated against an embedded JSON Schema (`schemaVersion: 1`), then against a node registry. Each registered node type owns a configuration schema and the branches it may emit. The graph must have exactly one `core.trigger`, reach every node from it, contain no cycle and use only branches the source node declares. Validation runs on every publish and again when a worker loads a version, so a stored definition that no longer compiles fails the run instead of executing partially.

Publishing creates an immutable `workflow_versions` row. Publishes use the latest version as an optimistic base and return a conflict when another publish won. An execution names a version when it is requested and stores that number, so later publishes never change a queued or running execution.

Expressions use CEL with `input` and the outputs of the node's ancestors as `nodes`. Each expression has a cost limit, each node a cumulative cost limit and a 100 ms deadline. `core.forEach` declares a maximum of 50 items. `core.fail` ends the run as failed with `workflow_stopped`; it is placed on a condition branch to mark an outcome reported by an external system as a failure. Inputs, outputs and stored results have size and depth limits. Failures produce stable error codes and never include evaluated data.

The execution request and its River job are inserted in one transaction. The worker processes one node per transaction: it locks the execution row, verifies `next_node` against the stored node records, evaluates the node, inserts its record and advances `next_node`. A retried or rescued job rebuilds its state from those records and continues at the first node without a result. Committed nodes are never evaluated again. Stuck jobs are rescued after five minutes. If the River job no longer exists or was cancelled, discarded or completed while the execution is still in progress, reading the execution marks it failed with `execution_interrupted`.

Untaken branches mark their exclusive downstream nodes as skipped. A node runs when at least one incoming edge is satisfied, so branches can merge. The first failed node ends the execution.

Phase 3 nodes are pure. Side-effecting nodes such as Jira writes need idempotency keys and reconciliation of uncertain writes before a retry. They belong to Phase 5.
