#!/bin/sh
# Update the SelfRC module on the USB phone in place, without reflashing:
# the arm64 binary (dist/bin/selfrcd-arm64, from tools/build.py) and module.prop.
#
#   sh tools/deployphone.sh
#
# The running binary can't be overwritten, so it is renamed over (mv). The
# device-side steps run from a pushed script: inline `su -c "...$M..."` would
# have the outer shell expand $M before su sets it.
set -eu
export MSYS_NO_PATHCONV=1
# More than one phone or emulator attached: ANDROID_SERIAL=<adb serial> sh tools/deployphone.sh
if [ -n "${ANDROID_SERIAL:-}" ]; then export ANDROID_SERIAL; fi
cd "$(dirname "$0")/.."

mkdir -p dist; script=dist/.selfrc-deploy.sh # a relative path: Windows adb cannot see Git Bash /tmp
trap 'rm -f "$script"' EXIT
cat > "$script" <<'EOF'
set -e
M=/data/adb/modules/selfrc
T=/data/local/tmp
cp $T/selfrcd-new $M/bin/selfrcd.new
chown 0:0 $M/bin/selfrcd.new
chmod 755 $M/bin/selfrcd.new
chcon u:object_r:system_file:s0 $M/bin/selfrcd.new
mv -f $M/bin/selfrcd.new $M/bin/selfrcd
cp $T/selfrc-module.prop $M/module.prop.new
chmod 644 $M/module.prop.new
mv -f $M/module.prop.new $M/module.prop
rm -f $T/selfrcd-new $T/selfrc-module.prop $T/selfrc-deploy.sh
$M/bin/selfrcd restart
EOF

adb push dist/bin/selfrcd-arm64 /data/local/tmp/selfrcd-new >/dev/null
adb push module/module.prop /data/local/tmp/selfrc-module.prop >/dev/null
adb push "$script" /data/local/tmp/selfrc-deploy.sh >/dev/null
adb shell "su -c 'sh /data/local/tmp/selfrc-deploy.sh'"
sleep 6 # the supervisor brings the new binary up about 2 s after restart
adb shell "su -c 'grep ^version= /data/adb/modules/selfrc/module.prop; /data/adb/modules/selfrc/bin/selfrcd status 2>&1 | head -3'"
