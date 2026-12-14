# Runs once at install time (Magisk / Kitsune / KernelSU / APatch).
SKIPUNZIP=0

ui_print "- SelfRC 远控被控端"
if [ "$API" -lt 26 ]; then
  abort "! 需要 Android 8.0 或更高（这台是 API $API）"
fi

BIN="$MODPATH/bin/selfrcd-$ARCH"
if [ ! -f "$BIN" ]; then
  abort "! 不支持这台手机的处理器架构：$ARCH"
fi
mv -f "$BIN" "$MODPATH/bin/selfrcd"
rm -f "$MODPATH"/bin/selfrcd-*

mkdir -p /data/adb/selfrc
chmod 700 /data/adb/selfrc

set_perm_recursive "$MODPATH" 0 0 0755 0644
set_perm "$MODPATH/bin/selfrcd" 0 0 0755
for f in service.sh supervisor.sh action.sh uninstall.sh; do
  set_perm "$MODPATH/$f" 0 0 0755
done

# Start right away instead of at the next boot. The root manager only
# switches a module over when the phone restarts, so copy this version to
# where the running module lives and (re)start it from there; the next boot
# then installs the same files the usual way and starts them as always.
LIVE=/data/adb/modules/${MODID:-selfrc}

# put src dst: replace by rename, never rewrite in place. The running
# supervisor shell reads its script as it goes, and a running binary cannot
# be opened for writing.
put() { cp -af "$1" "$2.new" && mv -f "$2.new" "$2"; }

go_live() {
  [ "$BOOTMODE" = true ] || return 1                       # installed from recovery
  [ "$(getprop sys.boot_completed)" = 1 ] || return 1
  [ "$MODPATH" != "$LIVE" ] || return 1
  mkdir -p "$LIVE" || return 1
  for e in "$MODPATH"/*; do
    n=${e##*/}
    case "$n" in disable|remove|update|skip_mount|customize.sh|META-INF) continue ;; esac
    if [ -d "$e" ]; then                                   # bin/, webroot/, third_party/: one level deep
      mkdir -p "$LIVE/$n" || return 1
      for f in "$e"/*; do
        [ -f "$f" ] || continue
        put "$f" "$LIVE/$n/${f##*/}" || return 1
      done
    else
      put "$e" "$LIVE/$n" || return 1
    fi
  done
  chcon -R u:object_r:system_file:s0 "$LIVE" 2>/dev/null
  # Installing turns the module back on (the managers clear these too).
  rm -f "$LIVE/disable" "$LIVE/remove"

  # An older version running: restart it, and its supervisor brings up the
  # new binary within a few seconds. Wait until a new process answers.
  # Nothing running (first install, or stopped): "action" below starts it.
  sup=$(cat /data/adb/selfrc/run/supervisor.pid 2>/dev/null)
  # The SelfRC 被控端 App's copy running: stop it (as its "stop" button
  # does); the module takes over below and at every boot.
  if grep -q /data/adb/selfrc-app/ "/proc/$sup/cmdline" 2>/dev/null; then
    touch /data/adb/selfrc-app/disable
    i=0
    while [ "$i" -lt 15 ] && grep -q supervisor.sh "/proc/$sup/cmdline" 2>/dev/null; do
      sleep 1; i=$((i + 1))
    done
  elif [ -n "$sup" ] && grep -q supervisor.sh "/proc/$sup/cmdline" 2>/dev/null; then
    pid() { "$LIVE/bin/selfrcd" status --json 2>/dev/null | sed -n 's/^{"running":true,.*"pid":\([0-9]*\),.*/\1/p'; }
    old=$(pid)
    "$LIVE/bin/selfrcd" restart >/dev/null 2>&1
    i=0
    while [ "$i" -lt 40 ]; do
      sleep 1; i=$((i + 1))
      new=$(pid)
      [ -n "$new" ] && [ "$new" != "$old" ] && break
    done
  fi
  return 0
}

if go_live; then
  ui_print "- 已经启动，不用重启手机"
  ui_print ""
  # Starts the service if it is not running, opens the Tailscale login page
  # when a login is needed, and prints the state.
  "$LIVE/bin/selfrcd" action 2>&1 | while IFS= read -r line; do ui_print "  $line"; done
else
  ui_print "- 装好了。重启手机后："
  if [ -n "$KSU" ] || [ -n "$APATCH" ]; then
    ui_print "  在模块列表里点开 SelfRC，登录 Tailscale"
  else
    ui_print "  在 Magisk 模块列表里点 SelfRC 的「操作」按钮登录 Tailscale"
    ui_print "  （没有操作按钮的版本：终端里运行 su -c /data/adb/modules/selfrc/bin/selfrcd login --open）"
  fi
fi
