# Find and revisit sessions

**English** · [简体中文](sessions.zh-CN.md) · [Marro Client](../../README.md)

## Language on macOS

Click Marro in the menu bar and open Settings → General → Language / 语言. Choose System Default, 简体中文 or English. Save your work, then click Switch and Reopen. Marro returns to Settings without changing your system language or region.

The menu bar, Toolbox, book comparisons and share cards follow the app language. New timeline reviews and default briefings use that language too. Saved custom prompts, previous briefings and session content keep their original wording. To make a customized report follow the app language again, restore the default prompt for that report type and save it.

## Native macOS menu bar app

Compact indexes search titles, projects and paths by default. In Settings → Storage, turn on **Index new local session content** to search text collected on this Mac from then on. Earlier records are not backfilled. Turning it off removes the full-text index.

Marro keeps usage, costs, titles and short excerpts for analysis. Details and exports read full text from the original source. If a file has changed, been deleted or is on an offline host, some text may be missing. Check the source and connection, then click Refresh. Compact mode keeps synced statistics and summaries available offline. Reading or exporting the original text from an SSH file source requires a connection to that host.

On first launch, choose **View Local Usage First** or set workdays, shift times, the weekly cutoff and menu bar appearance. The hourly option shows a rolling 60 minutes. Reopen the assistant from Settings to edit these choices.

In step two, choose **Icon + provider quota for the latest local session**. The menu bar shows the provider name and the lowest remaining percentage across quota windows, or the account balance. Hover for all readings. Marro uses only the most recently updated session on this Mac and refreshes the matching local account every five minutes. An unknown provider or a failed lookup leaves just the icon. A zero balance or quota remains visible. SSH activity cannot switch the provider.

Open Work Timeline, Briefings and Settings directly from the menu. Use **Open Panel** for other pages. The workspace remembers its size and position. Press ⌃⌘S to toggle the sidebar or drag its divider to resize it. Open Marro again from Finder to bring the window back if the menu bar icon is hidden. Press ⌘, for Settings.

Pin templates in Toolbox to include them in the Prompts submenu. Click to use that prompt’s default copy mode or Option-click to use the other mode once. Copying never executes the command.

Turn on **Notify me when a briefing is ready** in Settings → General. Marro requests macOS permission the first time you turn it on and respects existing permission. Alerts identify the report type and open the report when clicked. A report you’re reading updates in place without an alert. Empty or failed periods also stay silent.

**Usage and balances** shows local provider accounts. The menu defaults to token consumption by tool. Choose provider quotas in Settings → General or enable the toggle on the accounts page. Cards only appear for providers with a reading, including zero. Each shows the balance or the window with the lowest percentage remaining. Codex also shows the credit balance when available, even while you hover over the card. Antigravity shows both the five-hour and weekly limits for that model group. OpenCode Go shows the remaining quota for each available window (five-hour, weekly, and monthly). The thin line marks the share of time left in the window. After one day of a weekly window, it sits at 6/7. A bar ending left of the line indicates faster spending, and a bar extending past it indicates slower spending. Monthly windows are estimated by counting back one calendar month from the reset. No line appears without a valid window and reset time. Hover over a subscription card to see how long remains until each reset. The last minute counts down in seconds. Rows with one or two cards also show the local reset date and time. In three-column rows, click for exact times. A dash indicates a missing or expired time. Move the pointer away to see remaining quotas again. Click for details. Statistics below still cover all hosts. Account data refreshes every five minutes while displayed and on demand.

- Codex and Antigravity use local CLI sessions. For Claude Code, sign in and follow the status line setup on the card. Marro forwards the original input and caches only numeric percentages and reset times. Readings expire after 30 minutes. Pi is excluded.
- Save a separate key for OpenCode Go, Zen or DeepSeek in macOS Keychain from this page, or supply `OPENCODE_GO_API_KEY`, `OPENCODE_ZEN_API_KEY` or `DEEPSEEK_API_KEY` in the app environment. Both OpenCode services also accept `OPENCODE_READ_KEY` and `OPENCODE_API_KEY`. Finder launches may lack terminal variables.
- If a saved key needs authorization, click 授权读取 for that account. Check that the macOS prompt identifies Marro Keys and the Marro keychain item. Choose Always Allow to remember access for that item. Each account may need separate approval. Background refreshes do not prompt for a password.
- Marro falls back to the matching `opencode-go`, `opencode` or `deepseek` entries in global OpenCode settings and login records. Check workspace and `billing:read` permissions if the console denies access. For failed queries, the accounts page shows each failed endpoint and its HTTP status. A 401 indicates failed authentication and a 403 indicates access was denied. These balances are independent of estimated session costs.

At launch, Marro reserves a fixed width for your chosen style and metric. Totals, resets and live increments leave neighboring icons in place. Costs of $10,000 or more use compact units such as K and M. Hover to see the full amount.

A dot on the Marro icon and a badge beside Briefings in the menu mark today's unread morning report. Open Briefings or click the morning report banner. Both indicators clear when the report text appears. This Mac remembers the version you read and alerts you again if the report is regenerated. In numbers-only mode, the reminder appears in the tooltip and menu.

Enable live menu bar usage in Settings → General to see whole K, M or B token counts or costs to two decimal places. Hover for the full token count. The selected daily or rolling 60-minute total includes all hosts. Icon-only mode skips the extra watches.

Every 1,000 tokens or $0.01 of cost across all hosts adds to the top line. Smaller amounts carry over. The top line stays visible for ten seconds, then disappears and the total returns to the center. Reaching the threshold again adds to the visible amount and restarts the ten-second timer. SSH syncs keep their usual schedule. Remote usage contributes to the increment when it enters the total. A new day or a change of metric resets accumulation. Unpriced activity produces no cost increment.

Select one or more machines and projects in the report menus. An entry must match any selected machine and any selected project. Choose All or uncheck the last item in either menu to remove that restriction. Filtering is local and never calls a model. The body, sources, related tasks, and Markdown copy and export follow the selection. Original citation numbers stay intact. Overviews spanning multiple selections are omitted. Usage and sync status still describe the whole report. Choose Clear Filters to restore all entries.

Daily and weekly reports combine repeated results within a session and use locally available commit subjects. When a working directory is missing, files from the session within the report window can identify a unique known project on the same machine.

Choose a compatible command-line tool and save to enable automated summaries. Morning reports cover activity since the previous shift ended. Morning reports group related actions by project and Orca bot without a four-item limit. Up to two locally generated suggestions point to failures or unverified work. Select a citation to inspect the evidence. Suggestions never run automatically. Older four-item local summaries can show additional work from their saved evidence. Daily reports focus on concrete results and weekly reports consolidate changes across days. Both supplement missed sessions and separate outstanding issues. Silent checks are filtered while failures and edits remain visible. Daily and weekly reports each span consecutive cutoffs in Mac local time. Overnight shifts belong to the start day. Keep Marro running. After sleep or a restart, only the latest missed period of each kind runs. Empty periods skip inference. Marro filters routine probes and prioritizes blockers, tests, commits and deployments. The selected tool may send topics, phase summaries, statuses and reference numbers to a model service and consume quota. Morning reports process eligible topics in batches sized to the model’s input budget, then summarize the highlights. The reader counts topics left out when an individual topic is too large or calls are limited. Only the Summary option is limited to 60 topics. Daily and weekly reports retain all eligible work items locally. Expand Report details to see the total and how many items were sent to the model. These counts are omitted from Markdown copies and exports. Marro estimates the input size against the active model’s reported context window, allowing space for the answer and CLI instructions. If the CLI does not identify the model or its capacity, the message defaults to 32 KiB. Larger inputs may increase cost and latency. Weekly reports reuse local daily facts and fill gaps from synced records without extra model calls. Expand sources to browse 25 items at a time.

Daily and weekly reports use one model call when the content fits. Larger reports can use multiple batches and a final synthesis if the verified notes fit together. Each scheduled batch and synthesis consumes one automatic attempt. When the quota runs out, Marro combines verified results with local records. Manual runs are outside the automatic limit.

Each new report includes the call count, tokens and USD cost for this generation. Expand the total for separate input, output, cache read and cache write counts. The CLI amount takes precedence over a local price estimate. Partial totals show how many calls they cover. Missing amounts remain unknown. Check your provider’s bill for charges. Copies and exports include usage. Reused daily facts do not add historical charges to weekly totals.

Daily and weekly reports group work by project and label each item with its matching smart groups. Projects use the host and working directory, falling back to the repository root. Overlapping groups share one entry. Ungrouped work stays under its project. Labels do not prove bot identity or trigger. Regenerate a report to apply changed rules. Existing reports retain their original labels.

The CLI receives temporary project and group aliases, short goals, action categories, outcomes and temporary references. Marro adds project and group names locally. Check these names before sharing a copy or export. Click a number to open the original record or expand a group of related attempts. Copied and exported Markdown includes a short source index. Related tasks still link to sessions in older reports.

The daily and weekly reader identifies the source of the text. Marro keeps valid parts of a mixed response and adds missing unresolved issues when needed. If the first attempt produces no usable text, a local overview appears without a success notification. Sync details normally stay collapsed. When new work records sync, choose Update Report to refresh the same window. The previous successful report stays readable during the update and after a failure.

Automatic updates after sync are off by default. Enable them in the third setup step to refresh scheduled reports about two minutes after the last change. The daily limit counts scheduled and automatic update attempts, including failures. Set it to zero to pause automatic reports. Manual requests and timeline reviews are outside this limit.

For manual generation only, keep the CLI, set the daily limit to zero and turn off **Auto-review timeline after 15 min of inactivity**. New users turn on timeline automation separately. Upgrading with an existing CLI preserves the previous behavior until you change it.

Manually generated morning reports use the last shift start as the cutoff. When automation is disabled, local records remain available in the timeline. Check login and quota before retrying failed reports in Briefings.

In Briefings, select a report type and click Prompt to view or edit its writing instructions. Sample full prompt shows the writing instructions and sample records without calling the model. Saving changes future manual and scheduled runs of that type on this Mac. Use Regenerate to update an existing report, or Restore Default and Save to reset the instructions. Keep secrets out of the prompt because it goes to the selected CLI.

Pick an SSH alias in Settings and check progress, the last successful sync and errors there. If a manual sync fails, the menu keeps the last data and shows the error and a retry button. Check the host list for individual sync failures.

Press ⇧⌘M, choose **Search Sessions…** from the menu or click the magnifying glass in the workspace toolbar. Navigate with the arrow keys and Return. Session details open on Insights. Switch tabs to see the conversation, estimated visible context or trajectory.

Hover over a path to see it in full or use the copy button to copy the original path. Models are ranked by recorded token usage and tools by call count. Expand either list to see all entries.

**Usage** defaults to the last 30 days. Choose **Today** to see hourly tokens or estimated costs since local midnight on this Mac. Select a bar to see the hour, amount and number of usage records. **7d**, **30d** and **All** show daily bars. Switching periods keeps your host and tool filters.

In **By model**, an arrow after a model name means the current selection includes multiple speeds. Click the row to see tokens and cost for each speed above the blue bar. **Base** includes standard usage and records with no speed information. The bar always represents the model’s total tokens. Switching speeds does not add session entries.

**By project** ranks projects by tokens and shows active sessions, tokens and cost. Each session counts once per project. For sessions spanning multiple days, only usage in the selected period contributes to tokens and cost. Marro uses recorded USD charges first and estimates the rest at known rates. A dash means no charge or estimate is available. A known zero appears as **$0.00**.

The menu compares tokens for the selected period with the estimated length of a book. The time range stays in place while the number of copies and book title scroll up every five seconds. The menu picks a different book each time you open it. The usage dashboard uses the filtered total. Hover to pause and see the estimate behind it. VoiceOver focus and the system Reduce Motion setting also pause rotation.

In the menu and usage dashboard, a light orange background marks Saturdays and Sundays on daily charts. Focus the Usage chart and press the Left or Right Arrow key to inspect hours or dates. Press Esc to return to the peak. A dash marks a positive value too small to draw as a full bar. A dot indicates zero, and a gap indicates an unknown amount. **All** includes the entire date range in totals. The daily trend, peak and active day count in share cards use up to 180 days of detail and indicate when the range is shorter than the total. The share heatmap shows up to 91 days.

The menu counts each session updated in the selected period once. Usage and Share show session entries from usage records grouped by day, host, tool and model. A session that spans dates or models can contribute more than one entry.

Choose **Copy Usage Details** in the menu and use the arrow keys to inspect readings for the selected tool. Press Return to copy a row. The 1-day view lists hours. The 7-day and 30-day views list dates.

In the macOS Share window, choose Usage, Current quota or Both. Hide sessions, token analogy, usage charts and insights independently. Hiding charts also hides the work summary.

Quota reflects local accounts regardless of the usage period or host filters. Select up to six windows, balances or credit amounts. Percentages indicate remaining quota. Reset times are optional and hidden by default. Refresh and check the preview before saving.

Choose Compact for full-width charts or Side by side for a shorter card. Both formats use a width of 1200 pixels and adjust the height to the visible charts, quotas and insights. Changing formats preserves style, character and content selections.

Sharing from the menu bar defaults to the last 30 days. Sharing from the usage dashboard starts with its current filters. Choose today, the last 7, 30 or 90 days, or all history in the share window. This keeps the host and tool filters and leaves the dashboard unchanged. Shuffle the character, template, comparison or insights and save a local PNG.

For today and the last 7 days, each cell represents one hour. The outline marks the peak hour. Records compare available hourly data from the last 30 days under the same filters. The daily milestone marks when the running total first exceeded the previous best day. Ties and first observations do not count as records.

In the native macOS app, turn on **Show work summary** to write a caption or choose **Generate with AI**. Only generating or regenerating sends task goals and summarized outcomes to the configured briefing model and may incur charges. This uses the selected host, tool and date range, excluding hidden sessions and briefing exclusions. More than 80 work steps are sampled evenly down to 80. Review and edit the draft for private details before export. Return to the same dates, host and tool in this Share window to restore the draft. Closing the window clears all drafts. Style changes do not call the model.

In the cross-platform app, turn on **Show work summary** to include the two most frequent recognized tool categories, such as reading files and running commands. This option defaults to off and uses no session text.

### Session insights

Select multiple agents and filter by host, period or keyword. Switch the ring between eight estimated content categories and recorded token components. Rankings cover tools, commands, skills and projects. Missing arguments in older logs can limit command and skill coverage.

The 56-day heatmap counts usage events in UTC. The seven-day bars show tokens. Click a day to override the period and click again to clear it. Sort session cards by latest context and open a card to compare cumulative and incremental visible context. Select a prompt to jump to its position in the trajectory.

### Inspect one turn

Fast, Ultrafast and Persistent badges beside the session title reflect the latest response with recorded usage. Standard speed and missing speed data have no speed badge. If you change speed, Marro uses the latest setting when each usage record arrives. Requests in flight during a switch can fall on either side. Expand individual usage records in Insights to see any multiplier applied to an estimate. Provider-reported USD amounts stay unchanged. Persistent has no separate multiplier.

In a session's Insights tab, each bar sums recorded usage for one user turn. Select a bar to see its value or open the corresponding trajectory. Unmatched events are reported separately.

The trajectory has input, model, and tool lanes. Select a mark to jump to the record, or drag across an interval to zoom and filter. Clear filters to restore the full view. Recorded durations require explicit endpoints. Sequence mode works without timing data. Fold turns, tool groups or linked child calls from the toolbar. Search includes tool inputs and results, and temporarily expands groups.

The second setup step lets you switch the menu bar value between tokens and estimated USD cost for today or the last 60 minutes. Icon-only mode hides the value. Cost includes known prices only. A dash indicates no available amount.

### Filter sessions

In **Sessions** or **Projects**, open **Filters** beside the search field. The hidden count includes only sessions within the current host, tool, project and search results. Each session counts once even when several rules apply.

- **Started by** excludes agent delegations, scheduled tasks and system helpers by default. Manual sessions, forwarded requests and unknown sources stay visible.
- **Session type** includes primary sessions, spawned subagents, other subagents and unknown types. A scheduled task can start a primary session.
- **Sessions** also lets you exclude sessions in smart groups. Your Mac remembers these choices.
- Temporarily turn off the token threshold and directory rules independently. Open **Manage rules…** to change the saved global settings.

**Show all** clears the panel filters while keeping the search, host, tool and project. **Reset filters** restores the default sources, all types and saved rules, and includes grouped sessions.

Marro infers the trigger locally from tool metadata, early user messages and execution patterns. Matching titles on the same host, tool and project at the same minute on three or more distinct dates can indicate a schedule. Manual runs can match an automation template. These menus affect browsing and list subtotals only. Usage and cost totals stay intact.

### Smart Groups

In **Sessions**, select **Exclude sessions in smart groups** to hide sessions that match an active smart group or were added to one manually. Paused groups are ignored. This option is off by default. Your Mac remembers the setting, which affects only the session list and its subtotals.

Select **Sessions** in the sidebar, then choose **Smart Groups** from the control at the top. Choose a preset or create a group. You can also right-click a project or session and choose **Create Group from Directory** to start with its host and path. Groups include automated sessions and respect usage and hidden directory settings. Reopen or refresh the page to load new sessions.

To find scheduled tasks in a workspace, choose **All conditions**, set **Directory and descendants** to the workspace path (for example, `~/.orca/bots`), and set **Started by** to **Scheduled**. Manual runs may also match a schedule template or a recurring pattern.

**Message starts with** checks message headers and the first effective request separately. Matching ignores case. Use `*` after the initial text to skip characters. For example, `Check*database` matches “Check the production database”. **First request starts with** checks a literal prefix after removing headers. Both skip sessions that might inherit a parent’s messages.

Preview projects, sessions, triggers and overlap before saving. Select **Show all to adjust** to include or exclude sessions manually, or revert to the rules. Overrides take priority over group conditions but cannot reveal hidden sessions. Group totals may overlap. Rules stay on this Mac. Avoid entering secrets. Pausing or deleting a group leaves sessions, usage and historical reports intact.

### Export sessions by project

In Projects, right-click a project and choose **Export project sessions**, or open the project and select **Export sessions**. Check the host, directory and session count. The default exports the current filtered list. **All project sessions** includes library sessions hidden by usage, directory, role or trigger filters. Each project is scoped to one host and working directory, with the repository root as a fallback. Sessions missing both directories appear together under that host.

Choose a destination folder. Marro creates a new subfolder with one file per session per format. Open `index.md` to browse by title or `index.json` for IDs, filenames, record counts and known token totals. Markdown includes the conversation and tool records. JSON also includes structured trajectory data and individual usage events. You can export both formats together. Repeating the export preserves previous folders. Cancellation or failure cleans up the temporary files.

The export uses local data, including the latest synced SSH records. Tool arguments depend on the available source files and mirrors. Review these plain-text files before sharing. They may contain paths, code, credentials and tool responses.

### Hide low-usage sessions and working directories

Settings → Session filters hides sessions with fewer than 10,000 recorded tokens by default. Change the threshold or turn it off. Totals cover the entire session, regardless of the selected date range. Sessions with no known token counts remain visible.

Pick a host or all hosts and add an absolute working directory. You can choose an existing project path, select a local folder, or paste a remote path. The rule covers the directory and its descendants. The repository root is used when the working directory is missing. Directory rules remain active when the token filter is off.

Filters apply to projects, sessions, session insights, quick search and the work timeline. Use **Filters** in Sessions or Projects, the usage/path control in Insights, or the eye button in quick search to include hidden sessions temporarily. New reports exclude hidden directories. Select a host and enter `/` to exclude the entire host. Low usage filters affect smart group membership without excluding the work from reports. Hiding leaves stored records, collection, overall usage and costs unchanged.

### Toolbox

Select Toolbox in the main sidebar. Common Prompts opens by default. Click New or press ⌘N to add a title and prompt text. You can also add a category and a short description. Search covers all four fields. The description stays out of the clipboard. You can delete your own prompts. Built-in prompts can be edited and restored, and always stay in the library. Changes are stored locally.

Sourced presets keep their original English wording and mark excerpts. Search by author or click the author on a card or in the full view to open the source. The clipboard excludes the description and attribution.

Choose Edit from the card menu to set the default copy mode for that prompt. Prompts start in plain text mode, which works well for Handoff in an existing chat. Choose non-interactive CLI to make Copy CLI the primary action on the card and in the full view. The dropdown offers either mode for a single copy. Restoring the built-in content preserves this preference.

On a card or in the full prompt view, open the arrow next to Copy and choose Copy Non-interactive CLI. Edit the command template from the same menu to preview it with that prompt, or use the terminal button beside Search. All prompts share one local template independent of briefing settings.

The default is `codex e -C /tmp --ephemeral -s read-only --skip-git-repo-check {{PROMPT}}`. You can replace it with a command such as `pi -p {{PROMPT}}`. Keep one `{{PROMPT}}` placeholder. Marro quotes the full text as one argument for zsh or Bash, preserving line breaks. Check your template and arguments before running the copied command.

Use the plus and minus controls to add or remove preset entries. Removing an entry keeps your saved prompts. Marro saves the list locally. If you remove Common Prompts, the first available entry opens next time.

The model directory shows model capabilities, context limits and provider offers. The lowest input and output prices may come from different providers. Skills rankings preserve the original rank when filtered. Model and skill data load on demand and are cached for 24 hours and 15 minutes respectively. A manual refresh is available, and a failed refresh can fall back to a previously validated copy.

In **Model Fingerprint**, use **Quick Check · Codex CLI** with Node.js 22 or later and a signed-in local Codex CLI. Click **Copy Command**, paste it into Terminal, check the model after `-m` and reasoning effort after `-e`, then run it to see the results. Copying does not run the command. Running it uses your Codex subscription quota and requires no separate API key or endpoint. For configuration errors or timeouts, see the [Dubias CLI guide](https://lm.ikale.io/docs/en/cli/#codex-cli). You can also choose **Check Manually on Dubias** and submit number samples in your browser. Neither method proves which model answered.

In **Arena** or **Artificial Analysis**, select 7 or 30 days of usage and click **Check Rankings**. The period selects recent models from Usage. The leaderboard always uses the latest available data. Only **Check Rankings** and **Refresh** send requests. Opening the page, changing a selection or having no recorded model names sends none. Matching runs locally. Model names, usage and conversations stay on your Mac. Marro does not save the key or leaderboard.

- **Arena** offers Text (style control), WebDev and Agent. Marro filters the [Arena Leaderboard Dataset](https://huggingface.co/datasets/lmarena-ai/leaderboard-dataset) on Hugging Face under [CC BY 4.0](https://creativecommons.org/licenses/by/4.0/), keeping the publication date, original ranks and ratings. Agent uses IPS scores. A snapshot may lag behind the website.
- **Artificial Analysis** requires [your own API key](https://artificialanalysis.ai/api-key-management-redirect). Marro connects directly to the [free API](https://artificialanalysis.ai/data-api/docs/reference) and ranks all scored entries locally by Intelligence Index. Ties share a rank. This order may differ from the website. Results are for the authorized user's internal use under the [Data Platform Terms](https://artificialanalysiscdn.com/legal/ProDataPlatformTerms.pdf). Leaving this tool clears the key.

A model without a recorded reasoning level can match several entries. Each entry shows the local identifier below the leaderboard name. Unmatched names appear at the end.

The remaining tools show short guides. Links open in your browser. Toolbox does not send conversation content to these sites.


## Missing sessions from another client

Open **Settings → General → Session Sources → Local source paths** to see each client’s folders and database files. The list shows your home folder as `~`. Hover over a path to see it in full, or click the copy button on the right to copy the absolute path.

For a new location, choose the matching session format, click **Add Folder…**, then preview and apply. For a different JSONL layout, **Import Rules…** accepts a [source document](../examples/session-sources.json). See the [collection rules](../subsystems/harness.md).

Clients that open an existing session need no additional source. Removing a local source stops collection and keeps historical usage.

## macOS work timeline

Smart Review groups visible sessions by local day. It highlights the two longest phases, then lists phases by latest activity. Expand a phase to inspect its steps and open the original sessions. Routine checks, short exchanges and repeated attempts without results can be expanded below the timeline. Original Records retains the cross-day task list. Both views respect session visibility settings.

Verified indicates a recorded passing test. Follow-up flags a failure. Without verification, phases appear in progress or awaiting verification. Time spans include gaps between the first and last records. Phase token counts include attributable events only. See Usage for full totals.

When a briefing CLI is configured and automatic timeline reviews are on, Marro checks the past 24 hours every three minutes while running. Project activity becomes eligible after 15 minutes without updates. A batch contains up to 48 steps. The CLI may send shortened task descriptions, action categories, counts and test results to the model service and consume quota. Marro computes times and session links locally. Morning, daily and weekly reports reuse matching cached summaries and apply directory exclusions.

Choose a past day to summarize older work manually. Browsing and refreshing read local data only. Local groups remain available without a CLI or after a failure. The daily highlights list affected projects and intervals, the most recent failure reason and time, and the attempt count. Older entries may lack those details. After a connection failure or timeout, the next background checks retry at most twice, waiting at least 3 minutes and then 9 minutes. Automatic retries require auto-review, apply only to intervals within the past 24 hours and may consume additional quota. Retry other failures manually after resolving the issue. Successful intervals stay cached.

### Custom Pi models

Marro checks Pi’s default model in its noninteractive environment. When the default provider is enabled in Pi’s `custom_providers.json` and `extensions/pi-custom-provider.ts` is installed, briefings and timeline reviews load that extension explicitly. Matching uses `prefix` when present, then `id`. Automatic discovery of other extensions, project context, tools and session persistence remain off. Run detection again in Settings to check that the default model appears in the available catalog.

## Manage historical detail

On macOS with a compact index, open the storage section in Settings. Standard keeps 90 days of detail by default and targets about 200 MiB. Light keeps 30 days and targets about 100 MiB. Older sessions may be summarized sooner under storage pressure. Full stops future automatic summaries. Changing modes does not restore past event details.

Sessions, projects, daily tokens and costs remain available. Summarized records leave the text index and per-turn usage is discarded. Opening a session checks the original source on demand. If the file has changed, disappeared or is offline, only verified entries or the summary may be available. Marro leaves source files intact. Freed database pages are reused, so the file may stay the same size.
