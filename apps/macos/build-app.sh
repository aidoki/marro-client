#!/usr/bin/env bash
set -euo pipefail

ROOT_DIR="$(cd "$(dirname "$0")/../.." && pwd)"
MACOS_DIR="$ROOT_DIR/apps/macos"
DIST_DIR="$MACOS_DIR/dist"
mkdir -p "$DIST_DIR"
stage=$(mktemp -d "$DIST_DIR/.build.XXXXXX")
target="$DIST_DIR/Marro.app"
restore_build() {
  if [[ -d "$stage/previous.app" ]]; then
    if [[ -d "$target" ]]; then mv "$target" "$stage/failed.app"; fi
    mv "$stage/previous.app" "$target"
  elif [[ ! -d "$stage/Marro.app" && -d "$target" ]]; then
    mv "$target" "$stage/failed.app"
  fi
  rm -rf "$stage"
}
trap 'rm -rf "$stage"' EXIT
APP_BUNDLE="$stage/Marro.app"
CONTENTS="$APP_BUNDLE/Contents"
MACOS_BIN_DIR="$CONTENTS/MacOS"

echo "==> [1/4] Building Go Core (release)..."
mkdir -p "$MACOS_BIN_DIR"
(
  cd "$ROOT_DIR/core"
  CGO_ENABLED=0 go build -buildvcs=false -trimpath -ldflags="-s -w" -o "$MACOS_BIN_DIR/marro-core" ./cmd/marro
)

echo "==> [2/4] Building native macOS Swift app (release)..."
(
  cd "$MACOS_DIR"
  # Swift Build can otherwise stamp the deployment target as the linked SDK,
  # which makes AppKit use legacy controls and sizing.
  swift build -c release --disable-sandbox --product Marro \
    -Xswiftc -Xclang-linker -Xswiftc -isysroot \
    -Xswiftc -Xclang-linker -Xswiftc "$(xcrun --sdk macosx --show-sdk-path)"
  # Omit the linker's debug map, which contains absolute source and object paths.
  xcrun strip -S -o "$MACOS_BIN_DIR/Marro" .build/release/Marro
)

mkdir -p "$CONTENTS/Resources"
for lang in en zh-Hans; do
  mkdir -p "$CONTENTS/Resources/$lang.lproj"
  strings="$MACOS_DIR/Localization/$lang.lproj/Localizable.strings"
  plutil -lint "$strings"
  cp "$strings" "$CONTENTS/Resources/$lang.lproj/"
done
cp -R "$MACOS_DIR/Resources/." "$CONTENTS/Resources/"

echo "==> [3/4] Writing Info.plist (LSUIElement=true)..."
cat > "$CONTENTS/Info.plist" <<'PLIST'
<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
    <key>CFBundleDevelopmentRegion</key>
    <string>en</string>
    <key>CFBundleExecutable</key>
    <string>Marro</string>
    <key>CFBundleIconFile</key>
    <string>Marro.icns</string>
    <key>CFBundleIdentifier</key>
    <string>com.aidoki.marro</string>
    <key>CFBundleInfoDictionaryVersion</key>
    <string>6.0</string>
    <key>CFBundleName</key>
    <string>Marro</string>
    <key>CFBundlePackageType</key>
    <string>APPL</string>
    <key>CFBundleShortVersionString</key>
    <string></string>
    <key>CFBundleVersion</key>
    <string>5</string>
    <key>LSMinimumSystemVersion</key>
    <string>15.0</string>
    <key>LSUIElement</key>
    <true/>
    <key>NSHighResolutionCapable</key>
    <true/>
</dict>
</plist>
PLIST

echo "==> [4/4] Signing Marro.app..."
plutil -replace CFBundleShortVersionString -string "$(cat "$ROOT_DIR/VERSION")" "$CONTENTS/Info.plist"
# The local signing service validates the absolute output path.
if [[ -d "$target" ]]; then mv "$target" "$stage/previous.app"; fi
trap restore_build EXIT
mv "$APP_BUNDLE" "$target"
bash "$MACOS_DIR/sign-app.sh" "$target"
trap 'rm -rf "$stage"' EXIT
echo "Built $target"
