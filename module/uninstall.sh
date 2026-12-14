#!/system/bin/sh
# Runs when the module is removed: delete the Tailscale keys, passcode and logs.
pkill -f "/data/adb/modules/selfrc/bin/selfrcd" 2>/dev/null
rm -rf /data/adb/selfrc
