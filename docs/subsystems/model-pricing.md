# Usage estimates

The [Core pricing engine](../../core/internal/snapshot/pricing.go) loads cached model rates or the [bundled catalog](../../core/internal/snapshot/models-dev.json). Rates are in USD per million tokens. A missing price differs from a known zero price. Input, output, cache reads and cache writes use a single matching offer.

The [native model directory](../../apps/macos/Sources/MarroCoreKit/ModelDirectory.swift) presents model information in the app. Estimates depend on the available counters and model match. Subscription fees and provider-specific billing adjustments are outside these estimates.
