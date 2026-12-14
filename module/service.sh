#!/system/bin/sh
# Boot start: hand off to the supervisor and return right away.
MODDIR=${0%/*}
if command -v setsid >/dev/null 2>&1; then
  setsid /system/bin/sh "$MODDIR/supervisor.sh" </dev/null >/dev/null 2>&1 &
else
  nohup /system/bin/sh "$MODDIR/supervisor.sh" </dev/null >/dev/null 2>&1 &
fi
