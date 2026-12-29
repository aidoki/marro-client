#!/usr/bin/env bash
set -euo pipefail
cd "$(dirname "$0")/.."
bin=$(mktemp -d "${TMPDIR:-/tmp}/marro-share.XXXXXX")
trap 'rm -rf "$bin"' EXIT
# Compile the same native code without starting the app, daemon or account readers.
swiftc -parse-as-library -module-name MarroCoreKit -emit-module -emit-library \
  Sources/MarroCoreKit/{Localization,TokenAnalogy}.swift -emit-module-path "$bin/MarroCoreKit.swiftmodule" \
  -o "$bin/libMarroCoreKit.dylib"
swiftc -parse-as-library -I "$bin" -L "$bin" -lMarroCoreKit -Xlinker -rpath -Xlinker "$bin" \
  Sources/MarroApp/Share{Renderer,Charts,Details}.swift Share/verify.swift -o "$bin/verify-share"
"$bin/verify-share" "${1:-Resources}" "${2:-}"
