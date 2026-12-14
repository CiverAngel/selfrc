#!/bin/sh
# Select the newest installed Xcode, and refuse to go on below a minimum.
#
#   sh controller/ios/select_xcode.sh 27.1
#
# Why 27.1: iOS 27 gives the iPhone Duo's screens (folded 466x678, open
# 669x951 / 951x669) to an app only if it was built with the iOS 27.1 SDK or
# newer. An older SDK gets a shrunken compatibility window: the user's Duo
# showed the app at 375x667 folded and with black bars open (2026-12-11).
# GitHub's `xcode-27` runner image has Xcode 27.0-27.2; `macos-15` and
# `macos-26` stop at Xcode 16 / 26.
set -eu
MIN="${1:-27.1}"
pick=$(for x in /Applications/Xcode*.app; do
  v=$(/usr/libexec/PlistBuddy -c 'Print :CFBundleShortVersionString' "$x/Contents/Info.plist" 2>/dev/null) && echo "$v $x"
done | sort -V | tail -1)
v=${pick%% *}
x=${pick#* }
if [ -z "$pick" ] || [ "$(printf '%s\n%s\n' "$v" "$MIN" | sort -V | head -1)" != "$MIN" ]; then
  echo "::error::Newest Xcode here is '${v:-none}', need $MIN or newer (iPhone Duo full screen). Use the xcode-27 runner." >&2
  exit 1
fi
sudo xcode-select -s "$x/Contents/Developer"
xcodebuild -version
