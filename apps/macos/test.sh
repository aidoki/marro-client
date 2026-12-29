#!/usr/bin/env bash
set -euo pipefail
cd "$(dirname "$0")"
# Standalone Command Line Tools put Swift Testing outside the SDK search path.
support="$(xcode-select -p)/Library/Developer"
if [[ -z "${MARRO_E2E_CORE_BIN:-}" ]]; then
  mkdir -p .build
  export MARRO_E2E_CORE_BIN="$PWD/.build/test-marro-core"
  (cd ../../core && CGO_ENABLED=0 go build -o "$MARRO_E2E_CORE_BIN" ./cmd/marro)
fi
if [[ -d "$support/Frameworks/Testing.framework" ]]; then
  exec swift test -Xswiftc -F"$support/Frameworks" -Xlinker -F"$support/Frameworks" \
         -Xlinker -rpath -Xlinker "$support/Frameworks" -Xlinker -rpath -Xlinker "$support/usr/lib" "$@"
fi
exec swift test "$@"
