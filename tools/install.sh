#!/usr/bin/env bash
# Build (optional), install the APK and start the root helper on the connected phone.
#   tools/build.sh
#   tools/install.sh
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
APK="${1:-$ROOT/app/build/outputs/apk/debug/app-debug.apk}"
ADB="${ADB:-adb}"
PKG="dev.andybates.eightthree"

if [ ! -f "$APK" ]; then
  echo "APK not found at $APK — run tools/build.sh first." >&2
  exit 1
fi
if [ ! -f "$ROOT/daemon/ntg6d" ]; then
  echo "daemon/ntg6d not found — run tools/build.sh first." >&2
  exit 1
fi

if [ -z "${ANDROID_SERIAL:-}" ]; then
  ANDROID_SERIAL="$("$ADB" devices | awk 'NR>1 && $2=="device" {print $1; exit}')"
fi
if [ -z "$ANDROID_SERIAL" ]; then
  echo "No online adb device. Is wireless debugging on and connected?" >&2
  exit 1
fi
export ANDROID_SERIAL
A=("$ADB" -s "$ANDROID_SERIAL")
echo "== device $ANDROID_SERIAL"

if ! "${A[@]}" shell id 2>/dev/null | grep -q 'uid=0'; then
  echo "== requesting adb root"
  "${A[@]}" root || true
  for _ in $(seq 1 20); do
    if "${A[@]}" shell id 2>/dev/null | grep -q 'uid=0'; then break; fi
    sleep 0.5
  done
fi

echo "== installing APK"
"${A[@]}" install -r "$APK"
"${A[@]}" shell pm list packages | grep -q "$PKG" || { echo "package $PKG not installed" >&2; exit 1; }

# Start helper after the app exists so its data directory/UID is known.
"$ROOT/tools/start-helper.sh"

echo
echo "Installed. Open 'EightThree' on the phone."
echo "Before a car session: stop Android Auto, unplug the phone, press Start car session, THEN plug into the car's media USB port."
