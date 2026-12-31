# Usage estimates

The [Core pricing engine](../../core/internal/snapshot/pricing.go) loads cached model rates or the [bundled catalog](../../core/internal/snapshot/models-dev.json). Rates are in USD per million tokens. A missing price differs from a known zero price. Input, output, cache reads and cache writes use a single matching offer.

The [native model directory](../../apps/macos/Sources/MarroCoreKit/ModelDirectory.swift) presents model information in the app. Estimates depend on the available counters and model match. Subscription fees and provider-specific billing adjustments are outside these estimates.

## Speed and reasoning effort

Codex usage takes the response tier when present, then a turn override, then the most recent `thread_settings_applied` entry for the same thread. `priority` and `fast` both mean Fast. A request already in flight when settings change can be attributed to the new setting. Claude Code records speed in `message.usage.speed`. The session badge follows the last response with usage. Changing settings alone leaves it in place.

The [speed rates](../../core/internal/index/speed.go) apply to estimates for each deduplicated usage record. They follow [OpenAI API pricing](https://developers.openai.com/api/docs/pricing?latest-pricing=standard&latest-pricing-expanded=true) and [Claude fast mode pricing](https://platform.claude.com/docs/en/about-claude/pricing#fast-mode-pricing). For example, Fast on GPT-6.3-Astra uses 2× and Fast on GPT-5.5 uses 2.5×. The [GPT-6.2 Ultrafast introductory rate](https://developers.openai.com/api/docs/models/gpt-6.2-astra) depends on the request date. Missing speed data or a model without a known speed rate leaves the base price unchanged. Persistent can increase token usage and has no additional price multiplier.

Recorded USD charges, including zero, take precedence. Daily and hourly totals combine these charges with estimates for the remaining records. Speed changes leave token quantities and session counts unchanged.
