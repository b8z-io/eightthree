#!/usr/bin/env bash
# Push the root helper to the phone and start it over ADB (Wi-Fi ADB works).
# Requires an adb connection already in adb-root mode, or a userdebug build where `adb root` works.
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
ADB="${ADB:-adb}"
PKG="dev.andybates.eightthree"

if ! command -v "$ADB" >/dev/null 2>&1; then
  echo "adb not found in PATH" >&2
  exit 1
fi

# Pick the only/first online device unless ANDROID_SERIAL is set.
if [ -z "${ANDROID_SERIAL:-}" ]; then
  ANDROID_SERIAL="$("$ADB" devices | awk 'NR>1 && $2=="device" {print $1; exit}')"
fi
if [ -z "$ANDROID_SERIAL" ]; then
  echo "No online adb device. Is wireless debugging on and connected?" >&2
  exit 1
fi
A=("$ADB" -s "$ANDROID_SERIAL")
echo "== device $ANDROID_SERIAL"

if ! "${A[@]}" shell id 2>/dev/null | grep -q 'uid=0'; then
  echo "== requesting adb root (LineageOS userdebug)"
  "${A[@]}" root || true
  for _ in $(seq 1 20); do
    if "${A[@]}" shell id 2>/dev/null | grep -q 'uid=0'; then break; fi
    sleep 0.5
  done
fi
if ! "${A[@]}" shell id 2>/dev/null | grep -q 'uid=0'; then
  echo "adb shell is not root. Use a LineageOS userdebug/eng build or start adbd as root, then retry." >&2
  exit 1
fi

echo "== installing helper"
"${A[@]}" push "$ROOT/daemon/ntg6d" /data/local/tmp/ntg6d >/dev/null
"${A[@]}" shell chmod 755 /data/local/tmp/ntg6d

if "${A[@]}" shell pm path "$PKG" >/dev/null 2>&1; then
  UID_APP="$("${A[@]}" shell stat -c %u "/data/data/$PKG" | tr -d '\r')"
else
  UID_APP=-1
fi
echo "== app uid: $UID_APP"

WAIT_OPT=""
if [ -n "${NTG6_WAIT_SECONDS:-}" ]; then WAIT_OPT="--wait-seconds $NTG6_WAIT_SECONDS"; fi
echo "== starting helper (detached)"
"${A[@]}" shell "pkill -x ntg6d 2>/dev/null || true; i=0; while pgrep -x ntg6d >/dev/null 2>&1 && [ \$i -lt 30 ]; do sleep 0.1; i=\$((i+1)); done; rm -f /data/local/tmp/ntg6d.sock; mv /data/local/tmp/ntg6d.log /data/local/tmp/ntg6d.prev.log 2>/dev/null || true; setsid nohup /data/local/tmp/ntg6d --uid $UID_APP --log /data/local/tmp/ntg6d.log $WAIT_OPT </dev/null >/dev/null 2>&1 &"
sleep 1.2
"${A[@]}" shell "ps -A | grep '[n]tg6d' || true; echo ---; tail -6 /data/local/tmp/ntg6d.log 2>/dev/null || true"
"${A[@]}" shell "ls -l /data/local/tmp/ntg6d.sock 2>/dev/null || true"
