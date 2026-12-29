#!/usr/bin/env bash
set -euo pipefail

app=${1:?Expected path to Marro.app}
core="$app/Contents/MacOS/marro-core"
config="$HOME/Library/Application Support/Marro/Signing"
identity=${MARRO_SIGNING_IDENTITY:-}
if [[ -z "$identity" && -d "$config" ]]; then
  identity=$(cat "$config/identity")
  [[ -n "$identity" ]] || { echo "Missing Marro signing identity" >&2; exit 1; }
fi

# Once configured, a missing identity must never silently change the app's Keychain identity.
if [[ -z "$identity" ]]; then
  echo "No signing identity configured. Using ad-hoc signatures."
  identity=-
elif [[ ! "$identity" =~ ^[A-Fa-f0-9]{40}$ ]]; then
  echo "Expected a 40-digit code signing certificate fingerprint" >&2
  exit 1
fi

# Independently build the small Keychain service so GUI/Core updates leave
# its code directory unchanged. Ad-hoc builds cannot authenticate XPC peers.
service="$app/Contents/XPCServices/MarroKeys.xpc"
if [[ "$identity" != - ]]; then
  root="$(cd "$(dirname "$0")" && pwd)"
  mkdir -p "$service/Contents/MacOS"
  cp "$root/Keychain/Info.plist" "$service/Contents/Info.plist"
  min_macos=$(plutil -extract LSMinimumSystemVersion raw "$app/Contents/Info.plist")
  swiftc -target "$(uname -m)-apple-macosx$min_macos" \
    -O -whole-module-optimization -module-name MarroKeys -D MARRO_KEY_SERVICE \
    "$root/Sources/MarroApp/AccountStorage.swift" "$root/Keychain/main.swift" \
    -o "$service/Contents/MacOS/MarroKeys"
  plutil -replace MarroKeyService -bool YES "$app/Contents/Info.plist"
elif [[ -d "$service" ]]; then
  rm -r "$service"
fi

# An optional local signer can access the developer's login keychain in a GUI session.
if [[ "$identity" != - && -z "${MARRO_SIGNING_IDENTITY:-}" && -x "$config/sign" ]]; then
  "$config/sign" "$app"
else
  if [[ "$identity" != - ]]; then
    codesign --force --options runtime --sign "$identity" "$service"
  fi
  codesign --force --options runtime --sign "$identity" --identifier com.aidoki.marro.core "$core"
  codesign --force --options runtime --sign "$identity" "$app"
fi

codesign --verify --deep --strict "$app"
if [[ "$identity" != - ]]; then
  verify_identity() {
    codesign --verify --strict -R="identifier \"$1\" and certificate leaf = H\"$identity\"" "$2"
  }
  verify_identity com.aidoki.marro "$app"
  verify_identity com.aidoki.marro.core "$core"
  verify_identity com.aidoki.marro.keys "$service"
fi
