#!/usr/bin/env bash
# Build the dev-mode daemon and (re)start it on the USB phone, next to the
# real service. The console is then at http://localhost:18090/ (the preview
# config "selfrc-phone-usb" forwards the port). It has its own state dir and
# its own passcode; the user's real service and passcode are untouched.
#
#   tools/devphone.sh          build + restart
#   tools/devphone.sh stop     stop it and delete every dev file on the phone
#
# Pitfalls this script already handles:
# - the daemon rewrites its command line to "selfrcd run ...", so kill it by
#   the --dev-listen flag, never by path (pkill -f <path> also kills the shell
#   running the command, and the copy then fails with "text file busy");
# - the process dies with the adb session unless adb stays attached a moment,
#   so the start command sleeps and is cut by `timeout` (exit 124 is fine).
set -u
cd "$(dirname "$0")/.."
export MSYS_NO_PATHCONV=1
if [ -n "${ANDROID_SERIAL:-}" ]; then export ANDROID_SERIAL; fi # pick one of several attached devices
D=/data/local/tmp/selfrcdev
S=/data/local/tmp/selfrcdev-state

if [ "${1:-}" = "stop" ]; then
  timeout 10 adb shell "su -c 'pkill -f \"dev-[l]isten\"; rm -rf $D $S /data/local/tmp/selfrcd-dev /data/local/tmp/selfrcdev-stderr.log'"
  adb forward --remove tcp:18090 2>/dev/null
  echo "dev instance stopped and removed"
  exit 0
fi

CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build -trimpath -tags "ts_omit_logtail selfrcdev" \
  -ldflags "-s -w -X main.Version=dev" -o dist/bin/selfrcd-arm64-dev ./cmd/selfrcd || exit 1
adb push dist/bin/selfrcd-arm64-dev /data/local/tmp/selfrcd-dev >/dev/null || exit 1
timeout 10 adb shell "su -c 'pkill -f \"dev-[l]isten\"; sleep 1; mkdir -p $D/bin $S && cp /data/local/tmp/selfrcd-dev $D/bin/selfrcd && chmod 755 $D/bin/selfrcd && cp /data/adb/modules/selfrc/scrcpy-server.jar $D/'" || exit 1
timeout 6 adb shell "su -c 'cd /data/local/tmp; SELFRC_DIR=$S setsid nohup $D/bin/selfrcd run --dir $S --module $D --dev-listen 127.0.0.1:8090 </dev/null >/data/local/tmp/selfrcdev-stderr.log 2>&1 & sleep 2'"
adb forward tcp:18090 tcp:8090 >/dev/null
code=$(curl -s -o /dev/null -w "%{http_code}" --noproxy '*' http://127.0.0.1:18090/)
echo "dev console: http://localhost:18090/ (HTTP $code)"
[ "$code" = 200 ]
