# Native sessions and insights

## Native macOS session index

The [library](../../core/internal/index/library.go) groups sessions by recording host and directory. Quick search filters before limiting results and can return one excerpt per session. [Search regression](../../core/internal/index/search_test.go) · [Session library tests](../../core/internal/index/library_test.go)

The [context view](../../apps/macos/Sources/MarroCoreKit/SessionLibrary.swift) estimates visible prefixes at user messages by rounding each record's UTF-8 byte count up to units of four. Provider-private context and compaction boundaries are unknown. Usage charts read recorded events separately. [Fork tests](../../core/internal/adapters/fork_usage_test.go) and [replay tests](../../core/internal/ingest/fork_usage_test.go) cover inherited counters, incremental updates and archived copies.

## Native insight dashboard

[SessionInsightsPage](../../apps/macos/Sources/MarroApp/SessionInsightsPage.swift) combines machine and session filters with eight content categories and rankings. It uses Swift Charts and the [local insights endpoint](../../core/internal/index/insights.go). The session list omits archive-only usage sources. Responses contain aggregates and listing metadata, with no record bodies or command arguments.

- The content ring estimates visible text in units of four UTF-8 bytes. The usage view shows source counters and splits included cache and reasoning according to recorded flags. Missing values remain unknown. Components and reported totals may differ when sources omit counters.
- Context is the latest available prompt prefix of each matching session, independent of the spending period. A single session can also show changes at successive user messages.
- The UTC activity calendar spans 56 days, shaded by usage event count. The seven-day chart shows tokens. Both follow host, agent and query filters. Clicking a date overrides the selected period. Undated usage only contributes to all-time totals.
- The index caches per-session summaries. Record and usage mutations invalidate the affected session. A [one-time backfill](../../core/internal/ingest/overview_backfill.go) checks existing logs and mirrors against the ordered tool sequence. It skips unavailable sources, mismatches, gzip and historical OpenCode SQLite. Missing command and skill metadata cannot be recovered from a tool name alone.

[API and aggregation tests](../../core/internal/ipc/insights_test.go) · [Client filtering tests](../../apps/macos/Tests/MarroCoreKitTests/InsightSummaryTests.swift)

### Native trajectory and per-turn usage

The session detail endpoint enriches indexed records on demand using the existing local file, SSH mirror, or read-only local OpenCode query. Parameters stay out of the index. Unavailable or mismatched sources, remote OpenCode databases, and JSONL exceeding 64 MiB after decompression fall back to indexed facts. The native projection uses unique call hashes, source order, prompt boundaries and compatible native turn/activity IDs before pairing. Parent links require an earlier unique parent in the same turn. The duration view includes only explicit valid spans, while sequence mode includes untimed records.

The per-session usage chart numbers user prompts in context order. It resolves event associations by record ID, source identity, usage markers and unambiguous timestamps within observed bounds. The chart reports unmatched events and unknown totals separately. The menu bar metric is independent of icon style and defaults to tokens for existing preferences. The rolling cost window uses the same event interval as rolling tokens and the existing price table.

### Session visibility

The macOS app keeps a versioned local display preference. Filtered requests pass an optional JSON visibility parameter over the local socket. An omitted filter preserves the unfiltered API. Session and insight listings mark matching rows with Hidden so the view can toggle them without another fetch. Grouped search and the timeline exclude matching sessions before limiting results. Mixed timeline tasks keep their precomputed summaries and show links to visible activities only.

Use the sum of normalized event totals across all dates. An unknown sum is distinct from zero. Directory rules use a literal, case-sensitive path component prefix against cwd with a repository-root fallback and optional host ID. These filters do not control access, ingestion, pricing, or report generation.
