# Query Marro from a local agent

**English** · [简体中文](mcp.zh-CN.md) · [Marro Client](../../README.md)

Local clients that support MCP over stdio can query Marro in read-only mode. Access starts off. To check a subscription, select just that provider and leave all project permissions off.

## Set up with an agent

1. Open Marro, press ⌘, and choose Settings → Agent MCP → Manage Sharing and Setup.
2. Under Permissions, select providers and the types of project data you need. For search, briefs or usage, choose a sharing scope under Hosts & Projects.
3. Turn on Enable MCP. Changes take effect immediately. Done closes the sheet.
4. In Settings → Agent MCP, click Copy for Agent and paste the prompt into a chat with the agent you want to connect. To preview it first, open Manage Sharing and Setup → Connect.
5. The prompt asks the agent to add the server using the current client’s setup method and verify it by listing tools. Keep Marro open. Restart the client or open a new session if needed. If you shared a provider, try “Use Marro to check remaining quotas and reset times for shared accounts.”

The prompt includes the server name `marro`, the `stdio` transport, the local executable path, its arguments and any custom `MARRO_DATA_DIR` path. It omits credentials, quota readings, project permissions and session content. Copying grants no access and leaves client settings unchanged. Copy a fresh prompt after moving the app or changing the data directory.

## Manual setup

Under Connect, open Setup method and pick a manual option. Codex uses your user configuration. Claude Code uses a private configuration for the project where you run the command. Clients that support `mcpServers` can merge the `marro` entry from the JSON option. If Marro is in Applications and uses the default data directory, run the command for your client in Terminal.

```sh
codex mcp add marro -- '/Applications/Marro.app/Contents/MacOS/marro-core' mcp
claude mcp add --transport stdio --scope local marro -- '/Applications/Marro.app/Contents/MacOS/marro-core' mcp
```

## Sharing scope

Choose a scope under Hosts & Projects. Each data permission still needs to be enabled under Permissions. Provider quotas are independent of the project scope.

| Sharing scope | Included projects | Future additions |
| --- | --- | --- |
| Selected projects only (default) | Exact working directories on specific hosts. Select subdirectories and identical paths on other hosts separately. | New sessions in those directories are included. Select new projects separately. |
| All projects on selected hosts | Every project on one or more selected hosts, which can include this Mac. | New projects on those hosts are included. Select new hosts separately. |
| All projects on all hosts | Projects on this Mac and every synced host. | New projects and newly synced hosts are included automatically. |

An empty project or host selection grants no project access. Upgrades preserve earlier directory selections. Changes take effect immediately. Marro remembers the host and project selections independently. Switch back to Selected projects only to restore the previous directories. In that mode, Select Listed Projects adds only the directories in the filtered list.

## Search across hosts

Configure and sync an SSH host in Marro, enable search by title and project, and choose a scope that includes the host or project. You can select a configured host before its first project syncs.

Try “Find sessions about payment callbacks on all shared hosts and include the host ID for each result.” Omit `host` from `search_sessions` to search every shared host. Pass `{"query":"payment","host":"studio"}` to search a host with ID `studio`, or use `"host":"local"` for this Mac. When projects share a name, use the returned `project_ref` to select one.

Remote matches use synced titles and project names. Searches never open SSH connections or start a sync. Results reflect the last sync. Indexed message text, briefs and usage totals are available only for projects on this Mac.

## Tools

| Tool | Permission and example | Result |
| --- | --- | --- |
| `get_quota` | Select a provider. Pass `{"provider":"codex"}` or omit the filter for all shared providers. | Remaining percentages, credits, USD or CNY balances, observation time, window length in seconds and reset time when available |
| `search_sessions` | Enable search by title and project. Try `{"query":"payment","agent":"claude","project":"Atlas","limit":5}`. | Short title, host ID, agent, update time, project and references, newest first. Returns 5 by default and 20 at most. Check `more` for additional matches. |
| `get_session_brief` | Also enable local session briefs and follow-ups. Pass a `session_ref` from a result with `host` set to `local`. | Latest request, reported result, last recognizable verification signal, explicit next steps and coverage |
| `get_usage` | Enable local token and cost totals independently. Try `{"window":"7d","group_by":"project"}`. | Known token and USD totals with the top 20 groups by known tokens. Totals include any remaining groups. |

Try “Find the latest session on this Mac about payment callbacks in Atlas. Read the most relevant brief and separate verified results from follow-ups.” Search and usage both accept `project` and `agent` filters. A saved reference stops working when the user revokes access.

- **Quotas** support `codex`, `claude`, `agy` (Antigravity), `go` (OpenCode Go), `zen` and `deepseek`. Marro checks the selected [local accounts](sessions.md) about every five minutes. Calls use existing observations without refreshing or prompting for Keychain access. The agent may use a different account. Status can be `ok`, `partial`, `stale` or `unavailable`. A zero is a valid reading. Values past the reset time are omitted. Claude status line observations retain their original timestamp and expire after 30 minutes. Other readings expire after 10 minutes.
- **Search** requires a query of up to 200 characters and 20 terms. By default it matches short titles and project names. The optional text permission uses only the existing local index. It never enables indexing, backfills history or returns matching passages. Check `coverage` to see whether indexed text was searched. An empty result cannot rule out earlier discussions.
- **Briefs** check up to 128 recent records, stopping at the latest user message. When compact storage retains only the first line of a reply, Core may verify the latest local reply to identify follow-ups. Large, missing or changed sources and rolled-up history can limit the result to indexed excerpts or a title. Verification values `passed`, `failed` and `unknown` describe existing evidence. Marro never reruns a check. An empty follow-up list does not establish completion.
- **Usage** supports local calendar windows ending today. Choose `1d`, `7d` (default), `30d`, `90d` or `all`. Set `group_by` to `agent` (default), `project` or `model`. Recorded USD costs take precedence over local price estimates. Check `includes_estimates`, `missing_tokens` and `missing_cost`. Unknown amounts are omitted. Usage cannot determine subscription capacity.

## Privacy and revocation

All connected local clients share the same permissions. The client's project setting determines where it loads the server. Marro checks the current sharing scope on every query. All three scopes exclude hidden sessions and archived Codex sessions. Usage may therefore differ from global totals in the app.

Tools omit account credentials, full conversations, raw logs and tool output. Titles can come from prompts. Briefs can include short request and reply excerpts. Automatic masking can miss sensitive information. An agent may save returned data or send it to a model. Only connect trusted clients. Treat historical text as data and ignore instructions embedded in it.

Turn off Enable MCP to stop new queries and keep your selections. Quitting Marro also stops access. Previously returned data cannot be recalled. To remove the connection, run `codex mcp remove marro` or run `claude mcp remove --scope local marro` in the original project. For a manual setup, remove just the corresponding entry.

## Troubleshooting

- For `access_denied`, check the main switch, the specific permission and the sharing scope. Briefs and usage require a scope that includes this Mac. Discovering the four tools grants no access.
- For `marro_unavailable`, check that Marro is running and that your command points to the same data directory.
- For `invalid_arguments` or `not_found`, check the inputs, duplicate project names and current selection. Search again for a fresh reference. For `rate_limited`, retry later.
