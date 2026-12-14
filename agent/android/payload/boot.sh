#!/system/bin/sh
# Written by the SelfRC 被控端 App: starts the remote control at boot.
# The service removes this file itself when the app is uninstalled.
MOD=/data/adb/modules/selfrc
# An enabled SelfRC module starts it instead.
[ -f "$MOD/bin/selfrcd" ] && [ ! -f "$MOD/disable" ] && [ ! -f "$MOD/remove" ] && exit 0
[ -f /data/adb/selfrc-app/service.sh ] && exec /system/bin/sh /data/adb/selfrc-app/service.sh
