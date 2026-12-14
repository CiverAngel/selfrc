#!/system/bin/sh
# Keeps selfrcd running: restarts it when it exits (with backoff), stops it
# as soon as the module is disabled or removed in the root manager.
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

delay=2
while ! stopped; do
  # Keep the supervisor log small.
  if [ -f "$LOG" ] && [ "$(wc -c < "$LOG")" -gt 262144 ]; then mv -f "$LOG" "$LOG.1"; fi

  start=$(date +%s)
  "$MODDIR/bin/selfrcd" run >> "$LOG" 2>&1 &
  child=$!
  while kill -0 "$child" 2>/dev/null; do
    if stopped; then
      if [ -f "$MODDIR/remove" ]; then
        log "module removed: leaving the tailnet"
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
