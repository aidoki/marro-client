# Session collection

## Native macOS usage collection

The menu app indexes Pi session logs from `~/.pi/agent/sessions` and reads OpenCode from `~/.local/share/opencode/opencode.db`. Local overrides are `MARRO_PI_HOME` and `MARRO_OPENCODE_DB`. The file watcher covers the SQLite WAL. OpenCode v2 takes precedence over v1 for the same session ID. An updated session replaces its earlier usage entries, including provisional step totals.

SSH targets use the same default paths relative to the remote home. The previous default set of Codex, Claude Code and Antigravity gains Pi and OpenCode on load. Custom source lists stay unchanged. OpenCode export uses the remote Python 3 standard library in a read-only transaction. It returns the required session and message fields. When the revision list exceeds the command size budget, the exporter sends all sessions for local comparison. Pi uses the existing incremental JSONL reader.

Settings shows the latest attempt, last successful completion, scanned and updated files, written records, and the latest failure for each SSH target. Counts describe one pass. A successful pass can find no new records. Use the host filter and date range to inspect historical usage. The single-host action queues `POST /v1/sync/now?host=<host_id>` and returns HTTP 202. Repeated requests during an active pass reuse that pass. The snapshot reports `syncing`, `ok`, `offline` or `error`. Failed attempts preserve the previous success time.
