#!/system/bin/sh
# Keeps selfrcd running: restarts it when it exits (with backoff), stops it
# as soon as the module is disabled or removed in the root manager.
# The SelfRC 被控端 App runs this same script from /data/adb/selfrc-app; there
# a "package" file names the app, and uninstalling the app removes it all.
MODDIR=${0%/*}
DIR=/data/adb/selfrc
LOG=$DIR/logs/supervisor.log
PIDF=$DIR/run/supervisor.pid

mkdir -p "$DIR/run" "$DIR/logs"
chmod 700 "$DIR"

# Only one supervisor.
if [ -f "$PIDF" ]; then
  old=$(cat "$PIDF" 2>/dev/null)
  if [ -n "$old" ] && [ "$old" != "$$" ] && grep -q supervisor.sh "/proc/$old/cmdline" 2>/dev/null; then
    exit 0
  fi
fi
echo $$ > "$PIDF"

# Started from a root manager app (installing without a reboot), this shell
# sits in that app's process groups: Android kills or freezes them with the
# app. Move to the root of every cgroup hierarchy, where a boot start runs
# anyway, and out of the OOM killer's reach. selfrcd inherits both.
grep -E '^[^ ]+ [^ ]+ cgroup2? ' /proc/mounts | while read -r _ mnt _; do
  echo $$ > "$mnt/cgroup.procs"
done 2>/dev/null
echo -1000 > /proc/$$/oom_score_adj 2>/dev/null

log() { echo "$(date '+%Y-%m-%d %H:%M:%S') $*" >> "$LOG"; }

until [ "$(getprop sys.boot_completed)" = "1" ]; do sleep 2; done

stopped() { [ -f "$MODDIR/disable" ] || [ -f "$MODDIR/remove" ]; }

# Run by the app: is it still installed? The usual places first (cheap, every
# 5 seconds), then the package manager (an SD card, an update in progress).
# Three misses in a row count as uninstalled.
PKG=$(cat "$MODDIR/package" 2>/dev/null)
miss=0
gone() {
  [ -n "$PKG" ] || return 1
  for d in /data/app/"$PKG"-* /data/app/*/"$PKG"-*; do
    [ -d "$d" ] && { miss=0; return 1; }
  done
  if [ -n "$(pm path "$PKG" 2>&1)" ]; then miss=0; return 1; fi
  miss=$((miss + 1))
  [ "$miss" -ge 3 ]
}

delay=2
uninstalled=
while ! stopped; do
  # Keep the supervisor log small.
  if [ -f "$LOG" ] && [ "$(wc -c < "$LOG")" -gt 262144 ]; then mv -f "$LOG" "$LOG.1"; fi

  start=$(date +%s)
  "$MODDIR/bin/selfrcd" run >> "$LOG" 2>&1 &
  child=$!
  while kill -0 "$child" 2>/dev/null; do
    gone && uninstalled=1
    if stopped || [ -n "$uninstalled" ]; then
      if [ -f "$MODDIR/remove" ] || [ -n "$uninstalled" ]; then
        log "module removed or app uninstalled: leaving the tailnet"
        "$MODDIR/bin/selfrcd" logout >> "$LOG" 2>&1
      fi
      log "module disabled or removed: stopping"
      kill "$child" 2>/dev/null
      wait "$child" 2>/dev/null
      break 2
    fi
    sleep 5
  done
  wait "$child"
  code=$?

  if [ $(( $(date +%s) - start )) -gt 60 ]; then delay=2; else delay=$((delay * 2)); fi
  [ "$delay" -gt 60 ] && delay=60
  log "selfrcd exited (code $code), restarting in ${delay}s"
  sleep "$delay"
done
rm -f "$PIDF"

# The app is gone: remove what it put here, like uninstalling the module
# does. Keep the shared state when the module is installed.
if [ -n "$uninstalled" ] && [ "$MODDIR" = /data/adb/selfrc-app ]; then
  rm -f /data/adb/service.d/selfrc-app.sh
  rm -rf /data/adb/selfrc-app
  [ -d /data/adb/modules/selfrc ] || rm -rf "$DIR"
fi
