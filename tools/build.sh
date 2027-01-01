#!/usr/bin/env bash
# Build the head-unit helper assets, the phone root helper and the Android APK.
# Requirements: Go 1.23+, Zig 0.14+, an Android SDK (platform 35, build-tools 35.0.0),
# Gradle 8.9+ and Java 17. aarch64-linux-gnu-gcc is only needed for pwnkit-gconv.so.
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
GO="${GO:-go}"
ZIG="${ZIG:-zig}"
GRADLE="${GRADLE:-gradle}"
ANDROID_HOME="${ANDROID_HOME:-${ANDROID_SDK_ROOT:-$HOME/Android/Sdk}}"
export ANDROID_HOME ANDROID_SDK_ROOT="$ANDROID_HOME"
ASSETS="$ROOT/daemon/assets"

echo "== 1/4 head-unit exploit + scanner assets =="
cd "$ASSETS"
if command -v aarch64-linux-gnu-gcc >/dev/null 2>&1; then
  aarch64-linux-gnu-gcc -shared -fPIC -DSHARED -nostdlib -ffreestanding \
    -fno-stack-protector -mbranch-protection=none -fno-builtin \
    -Wl,--hash-style=sysv -Wl,-z,noexecstack -Wl,-z,norelro \
    -o pwnkit-gconv.so pwnkit_gconv.c
  objcopy --remove-section .note.gnu.property pwnkit-gconv.so 2>/dev/null || true
  strip --strip-unneeded pwnkit-gconv.so 2>/dev/null || true
else
  echo "   (aarch64-linux-gnu-gcc not found; using committed pwnkit-gconv.so)"
fi
if command -v "$ZIG" >/dev/null 2>&1; then
  "$ZIG" cc -target aarch64-linux-gnu.2.17 -O2 -s -o pwnkit-launcher pwnkit_gconv.c
  "$ZIG" cc -target aarch64-linux-musl -Os -static -s -o rui_helper rui_helper.c
else
  echo "   (zig not found; using committed pwnkit-launcher / rui_helper)"
fi
LAUNCH_GLIBC="$(readelf -VW pwnkit-launcher 2>/dev/null | grep -o 'GLIBC_[0-9][0-9.]*' | sort -uV | tail -1 || true)"
echo "   gconv:   $(wc -c < pwnkit-gconv.so) bytes"
echo "   launcher:$(wc -c < pwnkit-launcher) bytes (max glibc: ${LAUNCH_GLIBC:-none})"
echo "   helper:  $(wc -c < rui_helper) bytes"

echo "== 2/4 phone root helper (static linux/arm64) =="
cd "$ROOT/daemon"
CGO_ENABLED=0 GOOS=linux GOARCH=arm64 "$GO" build -trimpath -buildvcs=false -ldflags='-s -w' -o ntg6d .
mkdir -p "$ROOT/app/src/main/assets"
cp -f ntg6d "$ROOT/app/src/main/assets/ntg6d"
echo "   daemon:  $(wc -c < ntg6d) bytes"

echo "== 3/4 Android APK =="
cd "$ROOT"
if [ -x "$ROOT/gradlew" ]; then GRADLE="$ROOT/gradlew"; fi
"$GRADLE" --no-daemon :app:assembleDebug
APK="$ROOT/app/build/outputs/apk/debug/app-debug.apk"
echo "   APK:     $APK ($(wc -c < "$APK") bytes)"
