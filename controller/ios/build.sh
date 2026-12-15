#!/bin/sh
# Build an UNSIGNED IPA of the SelfRC controller for iPhone / iPad.
# You sign it yourself (7-day free certificate, Sideloadly / AltStore / 爱思助手 ...).
#
#   sh controller/ios/build.sh        # on macOS, from anywhere
#
# Needs: macOS + Xcode 27.1 or newer (else the iPhone Duo gets a shrunken,
# letterboxed window; see select_xcode.sh), Go (version in go.mod), xcodegen
# (brew install xcodegen). gomobile is installed from go.mod's pinned x/mobile.
# SELFRC_ALLOW_OLD_SDK=1 builds with an older Xcode anyway (not for release).
# Output: dist/SelfRC-Controller-iOS-v<version>.ipa
set -eu
IOS=$(cd "$(dirname "$0")" && pwd)
ROOT=$(cd "$IOS/../.." && pwd)
BUILD="$IOS/build"
VERSION=$(sed -n 's/^ *MARKETING_VERSION: *"\(.*\)".*/\1/p' "$IOS/project.yml")

for t in go xcodebuild xcodegen; do
  command -v "$t" >/dev/null || { echo "missing $t" >&2; exit 1; }
done
mkdir -p "$BUILD"

# 1. Go core -> static xcframework (device + simulator).
cd "$ROOT"
go install golang.org/x/mobile/cmd/gomobile golang.org/x/mobile/cmd/gobind
PATH="$(go env GOPATH)/bin:$PATH"
gomobile init
rm -rf "$BUILD/SelfrcCore.xcframework"
gomobile bind -target=ios,iossimulator -iosversion=16.4 -tags ts_omit_logtail -ldflags="-s -w" -trimpath \
  -o "$BUILD/SelfrcCore.xcframework" ./controller/core

# 2. App pages: the same set the Android build packs (controller/android/build.py).
rm -rf "$BUILD/ui" && mkdir -p "$BUILD/ui"
cp "$ROOT"/controller/ui/*.html "$ROOT"/controller/ui/*.js "$ROOT"/controller/ui/*.css "$BUILD/ui/"
for f in app.css theme.js squircle.js; do cp "$ROOT/internal/web/static/$f" "$BUILD/ui/"; done
# Licenses travel with the app (tools/make_notices.py writes the notices).
for f in THIRD_PARTY_NOTICES.txt LICENSE; do
  if [ -f "$ROOT/$f" ]; then cp "$ROOT/$f" "$BUILD/ui/"; fi
done

# 3. Xcode project, then an unsigned release build.
cd "$IOS"
xcodegen generate --quiet
xcodebuild -project SelfRC.xcodeproj -scheme SelfRC -configuration Release \
  -sdk iphoneos -destination 'generic/platform=iOS' -derivedDataPath "$BUILD/dd" \
  CODE_SIGNING_ALLOWED=NO CODE_SIGNING_REQUIRED=NO CODE_SIGN_IDENTITY="" build

APP="$BUILD/dd/Build/Products/Release-iphoneos/SelfRC.app"

# 4. What it was really built against. Below the iOS 27.1 SDK the iPhone Duo
#    shows it in a compatibility window: refuse rather than ship that.
SDK=$(/usr/libexec/PlistBuddy -c 'Print :DTSDKName' "$APP/Info.plist")
MINOS=$(/usr/libexec/PlistBuddy -c 'Print :MinimumOSVersion' "$APP/Info.plist")
echo "built against $SDK (Xcode $(/usr/libexec/PlistBuddy -c 'Print :DTXcode' "$APP/Info.plist")), runs on iOS $MINOS+"
v=${SDK#iphoneos}
if [ "$v" = "$SDK" ] || [ "$(printf '%s\n27.1\n' "$v" | sort -V | head -1)" != 27.1 ]; then
  if [ "${SELFRC_ALLOW_OLD_SDK:-}" = 1 ]; then
    echo "warning: $SDK is older than iphoneos27.1: the iPhone Duo will letterbox this build" >&2
  else
    echo "::error::built against $SDK; the iPhone Duo needs the iOS 27.1 SDK or newer (sh controller/ios/select_xcode.sh 27.1)" >&2
    exit 1
  fi
fi

# 5. IPA = zip of Payload/SelfRC.app
rm -rf "$BUILD/Payload" && mkdir -p "$BUILD/Payload" "$ROOT/dist"
cp -R "$APP" "$BUILD/Payload/"
OUT="$ROOT/dist/SelfRC-Controller-iOS-v$VERSION.ipa"
rm -f "$OUT"
(cd "$BUILD" && zip -qry "$OUT" Payload)
echo "built ${OUT#$ROOT/} ($(du -h "$OUT" | cut -f1))"
