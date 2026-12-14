#!/system/bin/sh
# The root side of the SelfRC 被控端 App. The app runs it through su:
#
#   setup.sh install|start|stop|state  PAYLOAD LIBDIR PACKAGE
#
# install  put the service in place (only what changed) and start it,
#          unless the user stopped it; prints module, app or stopped
# start    start it (and keep starting it at boot)
# stop     stop it, also at boot, until "start"
# state    print module / app / stopped
#
# The service is the module's: /data/adb/selfrc-app holds bin/selfrcd,
# supervisor.sh, service.sh and scrcpy-server.jar, and a boot script in the
# root manager's service.d starts it, so no module and no reboot are needed.
# The state (Tailscale login, passcode, logs) stays in /data/adb/selfrc,
# shared with the module: switching between the two keeps the login.
APP=/data/adb/selfrc-app
MOD=/data/adb/modules/selfrc
BOOT=/data/adb/service.d/selfrc-app.sh
SRC=$2 LIB=$3 PKG=$4

# An installed, enabled SelfRC module runs the service; the app only shows it.
module_on() { [ -f "$MOD/bin/selfrcd" ] && [ ! -f "$MOD/disable" ] && [ ! -f "$MOD/remove" ]; }

running() {
  p=$(cat /data/adb/selfrc/run/supervisor.pid 2>/dev/null)
  [ -n "$p" ] && grep -q supervisor.sh "/proc/$p/cmdline" 2>/dev/null
}

# put SRC DST MODE: copy when different, by rename (a running script or
# program must not be rewritten in place). Returns 0 when it copied.
put() {
  cmp -s "$1" "$2" 2>/dev/null && return 1
  { cp -f "$1" "$2.new" && chmod "$3" "$2.new" && mv -f "$2.new" "$2"; } || { echo "复制 ${1##*/} 失败"; exit 1; }
  return 0
}

case "$1" in
install)
  if module_on; then echo module; exit 0; fi
  [ -f "$LIB/libselfrcd.so" ] || { echo "App 里找不到远控程序（$LIB）"; exit 1; }
  mkdir -p "$APP/bin" /data/adb/service.d /data/adb/selfrc || exit 1
  chmod 700 "$APP" /data/adb/selfrc
  changed=
  put "$LIB/libselfrcd.so" "$APP/bin/selfrcd" 755 && changed=1
  put "$SRC/supervisor.sh" "$APP/supervisor.sh" 755
  put "$SRC/service.sh" "$APP/service.sh" 755
  put "$SRC/scrcpy-server.jar" "$APP/scrcpy-server.jar" 644
  put "$SRC/boot.sh" "$BOOT" 755
  echo "$PKG" > "$APP/package"
  chcon -R u:object_r:system_file:s0 "$APP" 2>/dev/null
  if running; then
    # A new program in the app: the supervisor brings it up after a restart.
    [ -n "$changed" ] && "$APP/bin/selfrcd" restart >/dev/null 2>&1
    echo app
  elif [ -f "$APP/disable" ]; then
    echo stopped
  else
    /system/bin/sh "$APP/service.sh"
    echo app
  fi
  ;;
start)
  if module_on; then
    /system/bin/sh "$MOD/service.sh"
  else
    rm -f "$APP/disable"
    /system/bin/sh "$APP/service.sh"
  fi
  ;;
stop)
  # The supervisor sees this within 5 seconds and stops the service; at
  # boot it does not start either.
  touch "$APP/disable"
  ;;
state)
  if module_on; then echo module
  elif [ -f "$APP/disable" ]; then echo stopped
  else echo app
  fi
  ;;
*)
  echo "用法：setup.sh install|start|stop|state PAYLOAD LIBDIR PACKAGE"
  exit 2
  ;;
esac
