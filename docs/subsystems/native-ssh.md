# Native Core SSH collection

The native macOS app uses the SSH alias and source paths saved in each remote target. No separate listener or installation is required. Each direction of a two-way setup has its own target and checkpoint. Choose a unique host ID per machine. Adding one machine under two IDs will count its data twice.

## Choosing the source

The first read checks for the remote user's `~/.marro/run/core.sock` and curl. The command runs over the existing SSH connection and only sends GET requests through the remote Unix socket. It never forwards the socket. The SSH account still has its normal operating system permissions.

* If no Core is running, the same command enumerates the requested directories. A Core without the index endpoint (404) or with a different set of source paths (409) also falls back to file collection before the first successful index page.
* Newly added macOS targets set `discover_sources` to true. A compatible Core returns all its configured local sources, including both Antigravity roots when present. The saved `agents` paths remain available for legacy peers and file collection.
* For index transfers, targets without this flag and targets with `discover_sources: false` request only the paths in `agents`. Use this mode to restrict the scope. Codex includes the sibling archived_sessions directory. OpenCode matches the database file. Neither mode re-exports imported machines.
* After the first index page, temporary unavailability keeps the previous data and retries on the next poll. Start the remote Core again to resume. Changing the alias or configured paths starts a fresh negotiation.

## Index protocol

`GET /v1/peer/index` takes a JSON map of agent names to requested roots in `roots`, an opaque `epoch`, and a nonnegative integer `after`. With `discover=1`, the server resolves its own local roots. A request can specify a session count `limit` from 1 to 64 (default 64). Changing the limit preserves the cursor. Start with an empty epoch and zero. Persist the returned Epoch and Next together with each page. Continue while More is true. A change of database identity or source scope starts a new snapshot. Old peer members are reconciled only after its final page.

Each item contains a full changed session with records, overview facts, usage events and edges, or a deletion marker. The exporter retains the latest revision per session and reads each page in one SQLite snapshot. A page stops at 64 sessions or after about 4 MiB of record data. A single large session stays intact. Removing a source file keeps indexed history under the existing retention rules. Deleting a session from the source index propagates its deletion.

The receiver assigns its configured host ID, rebuilds search and daily totals locally, and keeps cached records available offline. Opening a session can fetch additional tool inputs and timing over SSH with a four-second timeout. Only matching records from a local session can supply those details. Tool inputs are never added to the replicated index.

## Transfer diagnostics

The native client requests up to 32 sessions. On a transient transfer failure it waits one second and retries the same cursor with a limit of four, then waits two seconds and requests one session. Authentication and host-key failures stop immediately. An initial connection failure with no response on an explicit file target reports offline immediately. The next poll resumes from the last committed page. A very large individual session can still exceed a slow link’s capacity.

The receiving index retains the latest 1,000 peer transfer attempts across hosts in `peer_transfers`. Bytes count command output before decoding, including framing, after SSH decompression. Elapsed time covers the SSH command, excluding local ingestion and retry delays. An `ok` result means the response decoded. Check `peer_sync` for committed progress. Diagnostics contain no response bodies, command strings or raw stderr.

```sql
SELECT host_id, datetime(started_ms/1000,'unixepoch','localtime'), elapsed_ms,
       bytes, attempt, page_limit, after_revision, sessions, result
FROM peer_transfers ORDER BY id DESC LIMIT 20;
```

## File collection

The [source catalog](harness.md#source-catalog) supplies the reader for each inventory section. An extra rule with `host_id` only applies to file reads from the configured target with that ID. Local additions never expand remote targets. Preview checks the rules without running SSH. When using peer index transfers, configure additions on the source machine instead.

One shell command lists all file sources, including Codex archives. GNU find prints metadata directly. Other hosts batch paths into stat invocations. Every poll still enumerates matching files. OpenCode continues to use its separate read-only SQLite export via Python 3.

For file collection, the standard roots `~/.codex/sessions`, `~/.pi/agent/sessions` and `~/.gemini/antigravity-cli` also discover the corresponding [launcher sources](harness.md#sessions-started-by-orca-t3-code-and-paseo). Custom roots stay scoped to their configured paths and existing archive rules. A remote Core serving its own index needs the same launcher support and source discovery enabled on the receiving target.

Orca journal reads use the remote Python 3 standard library and SQLite JSON functions. The inventory tracks the database and its WAL. A read-only query returns only selected message fields for changed sessions, or the requested native ID when opening a conversation. The database and WAL stay on the source machine. A changed Orca counter file or Oh My Pi transcript is read from the start because the launcher can repeat checkpoints or rewrite a title in place.

For ordinary appends, each batch contains at most 64 tails and 8 MiB including overlaps. Reads stop at the observed length. Short batches retry individually. Each tail must match up to 512 bytes of the previous mirror before appending. A mismatch triggers a full read of that file.
