# Session collection

## Source catalog

Core resolves the [built-in catalog](../../core/internal/source/builtin.json), per-agent overrides and explicit additions from `sources.json`. The app gets watch paths from `GET /v1/roots`. Settings uses `GET /v1/sources` for folder formats, default SSH paths and `local_paths`. Each entry pairs a client name with an absolute path in watch order. Readers that share a database contribute a single entry. The first work schedule screen includes a brief folder access notice. Additional controls are collapsed under **Settings → General → Session Sources**.

A folder can reuse an existing reader. A new JSONL layout can instead use the [declarative mapping example](../examples/session-sources.json). One file represents one full session, up to 64 MiB. Use a stable namespace for copies, stable IDs for events, and either per-event or monotone cumulative usage. Field paths select nested object properties. An independent namespace is for independent session IDs. Use the native reader for a copy of an existing native log.

The local preview uses a separate in-memory index. Saving validates the full catalog, atomically replaces the file, keeps one prior version and updates discovery. The parser revision in the cursor invalidates changed mappings while keeping existing native cursors and session IDs. Removing a local folder stops new reads and retains historical statistics. Source-backed details may be unavailable afterwards. See the [full contract in Chinese](../design/client-sources.zh-CN.md).

## Native macOS usage collection

The menu app indexes Pi session logs from `~/.pi/agent/sessions` and reads OpenCode from `~/.local/share/opencode/opencode.db`. Local overrides are `MARRO_PI_HOME` and `MARRO_OPENCODE_DB`. The file watcher covers the SQLite WAL. OpenCode v2 takes precedence over v1 for the same session ID. An updated session replaces its earlier usage entries, including provisional step totals.

SSH targets use the same default paths relative to the remote home. The previous default set of Codex, Claude Code and Antigravity gains Pi and OpenCode on load. Custom source lists stay unchanged. OpenCode export uses the remote Python 3 standard library in a read-only transaction. It returns the required session and message fields. When the revision list exceeds the command size budget, the exporter sends all sessions for local comparison. Pi uses the existing incremental JSONL reader.

Settings shows the latest attempt, last successful completion, scanned and updated files, written records, and the latest failure for each SSH target. Counts describe one pass. A successful pass can find no new records. Use the host filter and date range to inspect historical usage. The single-host action queues `POST /v1/sync/now?host=<host_id>` and returns HTTP 202. Repeated requests during an active pass reuse that pass. The snapshot reports `syncing`, `ok`, `offline` or `error`. Failed attempts preserve the previous success time.

## Sessions started by Orca, T3 Code and Paseo

Marro identifies a session by host, agent and native session ID. A launcher can reference an existing Codex, Pi or Antigravity transcript. These references do not add a second session. Two machines can have independent sessions with the same ID. Configure each machine once.

The default collector checks both `~/Library/Application Support/orca` and `~/.orca`. The paths below are relative to either directory.

| Source | Collection rule |
| --- | --- |
| `codex-accounts/*/home/{sessions,archived_sessions}` | Include private rollout directories. Skip links to the standard Codex tree. A live rollout takes priority over compressed and archived copies. |
| `background-run-usage/codex/<id>.jsonl` | Use cumulative counters only when a native rollout is absent. Repeated checkpoints contribute no extra tokens. Counters without a conversation appear in usage reports only. |
| `agent-session-domain.db` | Read visible user and assistant text from the current chat for direct Codex runs and failed Pi launches without a native transcript. Match Codex counters by ID. A later native transcript supersedes the fallback. Context size never contributes to token totals. |
| `agy-sessions/*/brain/<id>/.system_generated/logs/` | Prefer `transcript_full.jsonl` over `transcript.jsonl`. An upgrade reconciles older indexes that tracked both copies. |

Oh My Pi sessions under `~/.omp/agent/sessions` appear under Pi. Named workers use their session header ID and link to the parent transcript. Marro ignores empty placeholders and change logs. Assistant and auxiliary model calls share the entry ID used for deduplication. A matching standard Pi transcript takes precedence.

Setting an explicit root for an agent disables automatic launcher discovery for that agent. This applies to `MARRO_CODEX_HOME` or `CODEX_HOME`, `MARRO_PI_HOME` or `PI_CODING_AGENT_DIR`, and `MARRO_AGY_HOME` or `ANTIGRAVITY_HOME`. The other agents retain their own settings.
