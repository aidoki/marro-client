MACOS := apps/macos
DIST := $(MACOS)/dist
APP := $(DIST)/Marro.app
DMG := $(DIST)/Marro-$(shell cat VERSION).dmg

.PHONY: app app-macos dmg verify check check-fast check-go check-native check-share test

app: app-macos

app-macos:
	bash $(MACOS)/build-app.sh

dmg: app
	hdiutil create -ov -volname Marro -srcfolder "$(APP)" -format UDZO "$(DMG)"
	hdiutil verify "$(DMG)"

verify:
	codesign --verify --deep --strict "$(APP)"
	test "$$(plutil -extract CFBundleShortVersionString raw "$(APP)/Contents/Info.plist")" = "$$(cat VERSION)"
	test "$$(otool -l "$(APP)/Contents/MacOS/Marro" | awk '$$1 == "sdk" {print $$2}')" = "$$(xcrun --sdk macosx --show-sdk-version)"
	test "$$(otool -l "$(APP)/Contents/MacOS/Marro" | awk '$$1 == "minos" {print $$2}')" = "$$(plutil -extract LSMinimumSystemVersion raw "$(APP)/Contents/Info.plist")"
	@if test -d "$(APP)/Contents/XPCServices/MarroKeys.xpc"; then \
		test "$$(otool -l "$(APP)/Contents/XPCServices/MarroKeys.xpc/Contents/MacOS/MarroKeys" | awk '$$1 == "minos" {print $$2}')" = "$$(plutil -extract LSMinimumSystemVersion raw "$(APP)/Contents/Info.plist")"; \
	fi
	test -x "$(APP)/Contents/MacOS/marro-core"
	! otool -L "$(APP)/Contents/MacOS/Marro" | grep -q WebKit
	test -z "$$(find "$(APP)/Contents/Resources" -name '*.js' -print -quit)"
	bash $(MACOS)/Share/verify.sh dist/Marro.app/Contents/Resources

check-fast:
	cd core && go vet ./...
	cd $(MACOS) && swift build
	plutil -lint $(MACOS)/Localization/*.lproj/Localizable.strings

check-go:
	cd core && go vet ./... && go test ./...

check-native:
	bash $(MACOS)/test.sh

check-share:
	bash $(MACOS)/Share/verify.sh

check test: check-go check-native check-share
