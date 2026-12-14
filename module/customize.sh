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

ui_print "- 装好了。重启手机后："
if [ -n "$KSU" ] || [ -n "$APATCH" ]; then
  ui_print "  在模块列表里点开 SelfRC，登录 Tailscale"
else
  ui_print "  在 Magisk 模块列表里点 SelfRC 的「操作」按钮登录 Tailscale"
  ui_print "  （没有操作按钮的版本：终端里运行 su -c /data/adb/modules/selfrc/bin/selfrcd login --open）"
fi
