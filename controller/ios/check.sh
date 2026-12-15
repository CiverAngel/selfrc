#!/bin/sh
# iOS check on a Mac (CI runs it on GitHub's macOS machines, see
# .github/workflows/ioscheck.yml). Replays a real recorded stream
# (tools/ioscheck/fixture.json) in the iOS simulator, in Safari and in the
# SelfRC app's own WKWebView, drives it like a user (show bars → 画质 → 480p →
# 720p) and records what the player did plus screenshots.
#
#   PROFILE=duo sh controller/ios/check.sh   # iPhone Duo on iOS 27 (needs Xcode 27.1+), an iPad
#   PROFILE=old sh controller/ios/check.sh   # small old iPhone (SE 3rd gen = iPhone 8 screen) on
#                                            # iOS 16.4 / 17.0 (no MediaSource: the WebCodecs player),
#                                            # and an iPhone on iOS 18
#   -> controller/ios/build/check/
set -eu
PROFILE="${PROFILE:-duo}"
IOS=$(cd "$(dirname "$0")" && pwd)
ROOT=$(cd "$IOS/../.." && pwd)
BUILD="$IOS/build"
OUT="$BUILD/check"
rm -rf "$OUT" && mkdir -p "$OUT"
log() { echo "== $*" | tee -a "$OUT/devices.txt" >&2; }

# 1. The app for the simulator.
cd "$ROOT"
go install golang.org/x/mobile/cmd/gomobile golang.org/x/mobile/cmd/gobind
PATH="$(go env GOPATH)/bin:$PATH"
gomobile init
rm -rf "$BUILD/SelfrcCore.xcframework"
gomobile bind -target=iossimulator -iosversion=16.4 -tags ts_omit_logtail -ldflags="-s -w" \
  -o "$BUILD/SelfrcCore.xcframework" ./controller/core
rm -rf "$BUILD/ui" && mkdir -p "$BUILD/ui"
cp "$ROOT"/controller/ui/*.html "$ROOT"/controller/ui/*.js "$ROOT"/controller/ui/*.css "$BUILD/ui/"
for f in app.css theme.js squircle.js; do cp "$ROOT/internal/web/static/$f" "$BUILD/ui/"; done
cd "$IOS"
xcodegen generate --quiet
xcodebuild -project SelfRC.xcodeproj -scheme SelfRC -configuration Debug \
  -sdk iphonesimulator -destination 'generic/platform=iOS Simulator' -derivedDataPath "$BUILD/dd-sim" \
  CODE_SIGNING_ALLOWED=NO build -quiet
APP="$BUILD/dd-sim/Build/Products/Debug-iphonesimulator/SelfRC.app"
codesign --force --sign - "$APP" # ad-hoc: enough for the simulator
log "$(xcodebuild -version | head -1), app built against $(/usr/libexec/PlistBuddy -c 'Print :DTSDKName' "$APP/Info.plist")"

# 2. Simulators.
# device NAME_REGEX [RUNTIME_PREFIX]: udid of an available device whose name matches,
# on the newest runtime whose version starts with RUNTIME_PREFIX (any if empty).
# Creates one when the runtime is there but no such device is.
device() {
  xcrun simctl list -j | python3 -c '
import json, re, subprocess, sys
want, ver = re.compile(sys.argv[1]), sys.argv[2]
j = json.load(sys.stdin)
rts = [r for r in j["runtimes"] if r.get("platform", "iOS") == "iOS" and r["isAvailable"] and r["version"].startswith(ver)]
rts.sort(key=lambda r: [int(x) for x in re.findall(r"\d+", r["version"])])
for r in reversed(rts):
    for d in j["devices"].get(r["identifier"], []):
        if d["isAvailable"] and want.search(d["name"]):
            print(d["udid"]); print(d["name"], r["name"], file=sys.stderr); sys.exit(0)
    for t in r.get("supportedDeviceTypes", []):
        if want.search(t["name"]):
            u = subprocess.check_output(["xcrun", "simctl", "create", t["name"], t["identifier"], r["identifier"]], text=True).strip()
            print(u); print(t["name"], r["name"], "(created)", file=sys.stderr); sys.exit(0)
print("no device matching %r on iOS %s* (runtimes: %s)" % (sys.argv[1], ver, [r["name"] for r in rts]), file=sys.stderr)
sys.exit(1)
' "$1" "${2:-}"
}

boot() { # udid
  xcrun simctl boot "$1" 2>/dev/null || true
  xcrun simctl bootstatus "$1" -b >/dev/null
  xcrun simctl install "$1" "$APP"
}

# done_with udid: shut a simulator down before booting the next one. Two
# booted at once starved a hosted runner until GitHub lost contact with it
# (2026-12-14, the iPhone Duo + iPad mini job).
done_with() { xcrun simctl shutdown "$1" >/dev/null 2>&1 || true; }

# The oldest iOS this app supports is 16.4 (project.yml). macos-15 has iOS 18+
# only, so fetch an old runtime: 16.4 if this Xcode can still run it, else 17.0
# (also without ManagedMediaSource, so it takes the same WebCodecs path).
old_runtime() {
  for v in 16.4 17.0; do
    if xcrun simctl list runtimes | grep -q "iOS $v "; then echo "$v"; return 0; fi
    log "downloading the iOS $v simulator"
    if xcodebuild -downloadPlatform iOS -buildVersion "$v" >&2 || xcodes runtimes install "iOS $v" >&2; then
      xcrun simctl list runtimes | grep -q "iOS $v " && { echo "$v"; return 0; }
    fi
  done
  return 1
}

# 3. Harness server.
python3 "$ROOT/tools/ioscheck/server.py" --port 8000 --out "$OUT" > "$OUT/server.log" 2>&1 &
SRV=$!
# On CI also shut the simulators down: left running, they can stall the
# runner's own clean-up after the job until it hits the time limit.
trap 'kill $SRV 2>/dev/null || true; if [ -n "${CI:-}" ]; then xcrun simctl shutdown all >/dev/null 2>&1 || true; fi' EXIT
sleep 1
U="http://127.0.0.1:8000/"
RUNS=""

# shot udid file: never fatal (a failed screenshot used to end the whole check).
# The iPhone Duo has two displays and simctl wants one picked: "--display=1  LCD
# (primary) 1398x2034" is the folded outer screen, "--display=3  LCD-1 ..." the open one.
shot() {
  err=$(xcrun simctl io "$1" screenshot "$2" 2>&1 >/dev/null) && return 0
  for d in $(printf '%s\n' "$err" | sed -n 's/^ *--display=\([0-9][0-9]*\) .*/\1/p' | sort -n); do
    xcrun simctl io "$1" screenshot --display="$d" "$2" >/dev/null 2>&1 && return 0
  done
  printf 'screenshot failed: %s\n%s\n' "$2" "$err" >> "$OUT/screenshot-errors.txt"
  return 0
}

shots() { # name udid: screenshots while the harness drives the page (it taps at 3.0/3.6/4.2/10.5/12.5 s)
  sleep 2.6; shot "$2" "$OUT/$1-1-picture.png"
  sleep 1.4; shot "$2" "$OUT/$1-2-sheet.png"
  sleep 4.5; shot "$2" "$OUT/$1-3-480p.png"
  sleep 7.5; shot "$2" "$OUT/$1-4-720p.png"
  sleep 2.5
}

# started name secs: wait until the page under test has reported in (the
# harness reports as soon as it loads). The screenshots are timed from then
# on: a slow runner once spent longer than all of them loading the page, and
# the run came back empty.
started() {
  i=0
  while [ "$i" -lt "$2" ]; do
    [ -s "$OUT/$1.jsonl" ] && return 0
    sleep 1; i=$((i + 1))
  done
  echo "$1: the page did not report within $2 s" >&2
  return 1
}

safari() { # name udid. (Right after boot the simulator sometimes times out opening it: try twice, then skip.)
  RUNS="$RUNS $1"
  for try in 1 2; do
    if xcrun simctl openurl "$2" "$U?run=$1" || { sleep 10; xcrun simctl openurl "$2" "$U?run=$1"; }; then
      if started "$1" 60; then shots "$1" "$2"; else shot "$2" "$OUT/$1-noload-$try.png"; fi
    else
      echo "Safari did not open: $1 skipped" >&2
    fi
    xcrun simctl terminate "$2" com.apple.mobilesafari 2>/dev/null || true
    [ -s "$OUT/$1.jsonl" ] && break
    # The Duo's Safari (iOS 27.2) twice sat on its Start Page "loading
    # 127.0.0.1" right after boot, without ever asking the server (2026-12-14).
    if [ "$try" = 1 ]; then echo "Safari never loaded the page: $1, once more" >&2; fi
  done
  return 0 # summary.py reports a run that never started; the others still run
}

app() { # name udid [extra query]: the app's own WKWebView (simulator builds open SELFRC_TEST_URL directly)
  RUNS="$RUNS $1"
  if SIMCTL_CHILD_SELFRC_TEST_URL="$U?run=$1${3:-}" xcrun simctl launch "$2" com.selfrc.app >/dev/null; then
    if started "$1" 90; then shots "$1" "$2"; fi
  else
    echo "the app did not launch: $1 skipped" >&2
  fi
  xcrun simctl terminate "$2" com.selfrc.app 2>/dev/null || true
}

uishots() { # name udid: the device list and a phone's settings sheet, on the page's demo data
  for v in list sheet; do
    if SIMCTL_CHILD_SELFRC_UI_DEMO=$v xcrun simctl launch "$2" com.selfrc.app >/dev/null; then
      sleep 4; shot "$2" "$OUT/$1-$v.png"
    else
      echo "the app did not launch: $1 $v skipped" >&2
    fi
    xcrun simctl terminate "$2" com.selfrc.app 2>/dev/null || true
  done
}

probe() { # name udid: tools/ioscheck/probe.js in Safari, which ways of decoding work here (information only)
  xcrun simctl openurl "$2" "${U}probe.html?run=$1" || { sleep 10; xcrun simctl openurl "$2" "${U}probe.html?run=$1"; } || return 0
  for _ in $(seq 1 60); do grep -q '"ev": *"done"' "$OUT/$1.jsonl" 2>/dev/null && break; sleep 2; done
  xcrun simctl terminate "$2" com.apple.mobilesafari 2>/dev/null || true
}

case "$PROFILE" in
duo)
  # The user's phone (2026-12-11): iPhone Duo, iOS 27.2. simctl cannot fold or
  # unfold it, so whichever screen it boots on is checked here; the other
  # screen's sizes (folded 466x678, open 669x951 / 951x669) are checked in
  # Chrome (tools/webkit/harness_chrome.mjs VP=...).
  if D=$(device '^iPhone Duo' 27); then
    boot "$D"
    log "duo: $(xcrun simctl list devices | grep "$D" | head -1)"
    safari safari-duo "$D"
    app app-duo "$D"
    app app-duo-sq "$D" "&sq=force"     # squircle fallback forced: the path that hid the sheet's rows (2026-12-11)
    app app-duo-wc "$D" "&player=wc"    # the old-iPhone player, on the newest WebKit
    uishots ui-duo "$D"                 # the app's own list page and settings sheet (look at them)
    done_with "$D"
  else
    RUNS="$RUNS app-duo"; log "no iPhone Duo simulator"
  fi
  if P=$(device '^iPad mini' 27); then
    boot "$P"; log "ipad: $(xcrun simctl list devices | grep "$P" | head -1)"
    app app-ipad "$P" "&sq=force"
  fi
  ;;
old)
  if V=$(old_runtime) && S=$(device '^iPhone (SE \(3rd|SE \(2nd|8$)' "$V"); then
    boot "$S"
    log "old: $(xcrun simctl list devices | grep "$S" | head -1)"
    app app-old "$S"                    # no ManagedMediaSource before iOS 17.1: WebCodecs
    safari safari-old "$S"
    app app-old-sq "$S" "&sq=force"
    app app-old-bmp "$S" "&wcdraw=bitmap"   # the other way of drawing frames, for comparison
    uishots ui-old "$S"
    probe probe-old "$S"
    done_with "$S"
  else
    RUNS="$RUNS app-old"; log "no old iOS simulator (16.4 / 17.0)"
  fi
  if N=$(device '^iPhone (SE \(3rd|1[5-7]$|1[5-7] Pro$)' 18); then
    boot "$N"; log "ios18: $(xcrun simctl list devices | grep "$N" | head -1)"
    app app-18 "$N"
  fi
  ;;
*) echo "PROFILE must be duo or old" >&2; exit 2 ;;
esac

python3 "$ROOT/tools/ioscheck/summary.py" "$OUT" | tee "$OUT/summary.txt"
for r in $RUNS; do # a run that never reported is a failure too
  [ -s "$OUT/$r.jsonl" ] || echo "=== $r: no reports (did not start)  RESULT: MISSING" | tee -a "$OUT/summary.txt"
done
! grep -q "RESULT: [^O]" "$OUT/summary.txt"
