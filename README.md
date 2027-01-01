# EightThree

<p align="center"><img src="docs/icon.png" width="180" alt="EightThree icon"></p>

**Full-width Android Auto on a Mercedes-Benz MBUX NTG6 / HU6 head unit, using a OnePlus 5T as the USB helper — no MBLink licence, no Raspberry Pi, no ENET cable.**

This is an Android app plus a small root helper for the phone. It replaces the Raspberry Pi that
[MBUX-NTG6-Toolkit](https://github.com/CyberNinjaNo9/MBUX-NTG6-Toolkit) normally runs on and automates the
Android Auto fullscreen change that is described (but not field-tested upstream) in
[MBUX-NTG6-Toolkit PR #2](https://github.com/CyberNinjaNo9/MBUX-NTG6-Toolkit/pull/2).

```
OnePlus 5T (LineageOS, adb root) ── USB-C ── Mercedes MBUX NTG6 media port
        │
        ├─ app UI  ── local socket ── ntg6d (static Go root helper on the phone)
        │                              ├─ configfs USB NCM gadget (phone = 192.168.42.50)
        │                              ├─ GCF :2021 reverse shell → uid 1013 shell
        │                              ├─ PwnKit + systemd-run → transient full-caps root shell :4004
        │                              ├─ rui_helper (35 KB static aarch64 ELF on the head unit)
        │                              └─ RemoteUI stream patch + aap.ini / aap39.ini geometry
        └─ after applying: Restore phone USB → reconnect normally → Android Auto fullscreen
```

> **Read this first.** Only the **CarPlay** half of the underlying toolkit has been confirmed on a car
> by its authors. The **Android Auto** half is a careful combination of the public research recipe
> (RemoteUI's 720P resolution switch **and** the Android Auto INI geometry used by the commercial
> tools), but it has not yet been verified by the upstream project on an EQC. This app:
>
> * never patches blind — it locates the switch by log-string + ADR P/ADD anchor and checks every
>   original instruction before writing;
> * defaults to a **non-persistent bind-mount test** with automatic rollback if RemoteUI does not stay
>   active;
> * keeps a stock backup on the head unit and can revert;
> * tells you when a build is not recognised.
>
> You are modifying your own car's infotainment software. Use it on a car you own, keep the car powered
> during writes, and accept the warranty/bricking risk. See [Limits and honesty](#limits-and-honesty).

---

## What it does

1. **Replaces the Pi.** The phone already supports USB configfs NCM (you proved that with `gncm`).
   The helper stops Android's USB services, unbinds `g1`, builds its own gadget (`ntg6`) with the same
   USB IDs as the toolkit's Pi gadget, and assigns `192.168.42.50/24` to `usb0`.
2. **Gets a shell on the head unit.** It talks to the head unit at `192.168.42.1:2021`, uses the public
   GCF command injection (CVE-2023-34404), catches the dial-back shell on `:4004`, and escalates with
   PwnKit (CVE-2021-4034) into a transient full-capability root shell — exactly the chain the open-source
   toolkit uses. Nothing is installed permanently on the head unit for root.
3. **Inspects before touching.** It reads RemoteUI's md5 and size, finds
   `CVideoResolution720P::generateStreamConfigurationImpl` by its `.rodata` log string, and shows the
   resolution switch sites (on the known API 081 build these are `960×540`, `1280×720` and `1280×704`).
4. **Applies fullscreen Android Auto.**
   * **Binary:** rewrites the four-byte ARM64 `MOVZ Wd,#imm` resolution literals in the 720P switch so
     all three profiles emit **1920×720**. The original word must be a known resolution immediate.
   * **Config:** rewrites the Android Auto runtime files (`aap.ini`, `aap39.ini`) and the `/opt` template:
     `screenWidth=1920`, `displayWidth=1920`, `screenHeight=720`, `density=240`, `actualDensity=200`,
     `pixelAspectRatio=1.0`, `horizontalMargin=0`, `verticalMargin=0`, and appends the hidden
     `[ScreenInfo1080]` profile (`screenWidth=1920`, `screenHeight=1080`, `verticalMargin=360`,
     `horizontalMargin=0`, `fpsMax=60`, `density=240`, `actualDensity=200`,
     `decoderAdditionalDepth=0`, `pixelAspectRatio=1.0`). The AA library already contains the
     1920×1080 path but RemoteUI never writes that section, so the head unit advertises a 1080p video
     frame with 360 rows of vertical margin. Android Auto renders a true 1920×720 active area centred
     in that frame, avoiding the anamorphic 1280×720 → 1920×720 stretch.
5. **Lets you try before keeping.** `Enable fullscreen · test` bind-mounts the patched copy over the
   stock RemoteUI and restarts it. If RemoteUI does not become active, the helper unmounts and restores
   the INIs automatically. `Make permanent` writes the binary atomically inside a short read-write
   window, remounts `/` read-only, and rolls back automatically if RemoteUI fails its health check.
6. **Puts the phone back.** `Restore phone USB` unbinds our gadget, rebinds stock `g1`, restarts the USB
   HAL, and (best effort) restores SELinux. Reconnect the phone normally to use Android Auto.

The app does **not** use MBLink, MBTools, any licence, any account, any ENET/OBD cable, or any server.
Nothing phones home.

---

## What gets changed on the car

| Path | Change | Persistence |
| --- | --- | --- |
| `/opt/remoteui/bin/RemoteUI` | 5 × 4-byte `MOVZ` patches in the 720P switch (test: `/tmp/RemoteUI.test` bind-mounted; persist: atomic replace) | bind until reboot / on-disk until reverted |
| `/var/opt/remoteui/configuration/AndroidAuto/aap.ini` | geometry keys + added `[ScreenInfo1080]` (1920×1080, `verticalMargin=360`) | on `/var` |
| `/var/opt/remoteui/configuration/AndroidAuto/aap39.ini` | same keys and `[ScreenInfo1080]` | on `/var` |
| `/opt/remoteui/etc/configuration/AndroidAuto/aap.ini` | same keys and `[ScreenInfo1080]`, where present | on `/opt` (root remounted rw briefly) |
| `/var/opt/swmp/mbtk/fs/RemoteUI.orig` | stock RemoteUI backup | used for revert / auto-rollback |
| `/var/opt/swmp/mbtk/fs/ntg6_*.bak` | stock INI backups | used for revert |
| `/var/opt/swmp/mbtk/fc/` | toolkit scratch: capability proof + first-run pivot | read-only harvest, world-readable |

Root access itself is **transient**: a `systemd-run` unit running the shell loop, gone on head-unit
power-off. On future sessions the helper first tries to reuse that looping root channel for free;
otherwise it uses the warm path (one `:2021` fire) or cold path (the first run on a given head unit).
The `:2021` service is rate-limited (roughly four fires per boot), so the helper deliberately reuses
live channels and stops on errors instead of retrying forever.

---

## Requirements

**Phone**

* OnePlus 5T (`dumpling`) on LineageOS 22.2 userdebug/eng or any rooted Android with:
  * `CONFIG_USB_CONFIGFS_NCM=y`, configfs at `/config/usb_gadget`, a UDC under `/sys/class/udc`;
  * `adb root` available over Wi-Fi or USB;
  * SELinux switchable to permissive by the helper (LineageOS userdebug allows this).
* Android Auto working normally with the car **before** you start (sanity check: the head unit must
  have wired Android Auto enabled already).

**Car**

* Mercedes EQC / any NTG6 HU6 with a data-capable USB port marked with the phone/screen icon.
* Head-unit software ideally **API 081 or newer** (older builds may lack the required 720P function or
  may not have the `:2021` service / vulnerable `pkexec`).
* Car powered and display awake. A battery maintainer is ideal; engine running with ventilation is what
  the upstream toolkit recommends. Do not write while the vehicle is at risk of shutting down.

**Build machine (only to build/reinstall; not needed in the car)**

* Linux aarch64 (this project was built on the Omarchy MacBook), Java 17, Android SDK platform 35 +
  build-tools, Gradle 8.9, Go 1.23, Zig 0.14. The prebuilt `ntg6d` helper and head-unit payloads are
  already in the tree; build the APK once with `tools/build.sh` (or use a release APK). Reinstalling a
  built APK only needs `adb`.

---

## Build

```sh
export ANDROID_HOME=/path/to/android-sdk
# This Mac is aarch64 and the SDK's aapt2 is x86-64. If your SDK aapt2 is not native, point QEMU at
# an x86-64 sysroot (see "Building on aarch64 Linux" below). Native x86-64 build hosts do not need it.
tools/build.sh
```

Outputs:

* `app/build/outputs/apk/debug/app-debug.apk` — the app (debug-signed, ~3 MB; contains the helper too).
* `daemon/ntg6d` — static `linux/arm64` Go helper (~2.9 MB).
* `daemon/assets/rui_helper` — 35 KB static musl aarch64 helper pushed to the head unit.
* `daemon/assets/pwnkit-gconv.so`, `pwnkit-launcher` — rebuilt from the toolkit's GPL source
  (`pwnkit_gconv.c`), launcher linked for glibc 2.17 so it runs on the head unit's glibc 2.21.

### Building on aarch64 Linux

Google's SDK `aapt2` is x86-64. On this aarch64 Arch host QEMU user emulation is already registered via
binfmt, but the host has no x86-64 loader. The build above used:

```sh
# Debian libc6 + libgcc-s1 extracted into /tmp/opencode/x86_64-root (see shell history / project notes)
export QEMU_LD_PREFIX=/tmp/opencode/x86_64-root
export JAVA_HOME=/tmp/opencode/toolchain/jdk17        # needs jlink; a JRE is not enough
```

A native x86-64 Linux host or an SDK with a native aarch64 `aapt2` needs none of that.

---

## Install and start the helper

With the phone connected over Wi-Fi ADB (`<phone-ip>:5555` here) or USB:

```sh
tools/install.sh
```

This runs `adb root` if needed, installs the APK, pushes `ntg6d` to `/data/local/tmp/ntg6d`, reads the
app UID, and starts the daemon detached. Open **EightThree** on the phone. The helper card should
turn green ("Helper running").

After a phone reboot the helper is gone (everything on Android is back to stock USB). The app shows the
exact command to run; or simply run:

```sh
tools/start-helper.sh
```

The helper must run as root because it writes configfs, sets SELinux permissive for the session, stops
USB HAL services, and binds port 4004. It listens on `/data/local/tmp/ntg6d.sock` (mode 0600, owned by
the app UID).

---

## Use it in the car

1. **Park safely.** Car powered, display on, phone **unplugged** from the car. Android Auto should be
   working normally with a plain cable beforehand.
2. Open **EightThree** on the phone and press **Start car session**. The status goes
   `Preparing the phone… → Waiting for the car…`.
3. **Plug the phone into the car's media USB port** (the one marked with the phone/screen icon, not a
   charge-only port). The app will say `Car found. Linking…`, then `Opening the channel…` →
   `Escalating on MBUX…` → `Connected to MBUX.`
   * First run on a head unit takes the longer **cold path** (two PwnKit fires). Later sessions are
     warm and reuse the live root channel where possible.
   * If the media port is wrong, the display is asleep or firmware has patched CVE-2023-34404, the
     helper times out and stops; press **Stop & restore phone USB**.
4. Read the **Head unit** card. A supported build shows the RemoteUI hash, `3 profile pairs`, the
   current AA geometry (`displayWidth 1280`, `aspect 1.5`, etc.) and stock badge.
5. Press **Enable fullscreen · test**. RemoteUI restarts; the MBUX screen may flicker or go black for a
   few seconds. Do not unplug the phone while the app says `Applying fullscreen…`.
6. When it finishes, press **Restore phone USB**. Unplug the phone, plug it back in normally and let
   Android Auto start. Check:
   * the image uses the whole width (compare a map at the same zoom and position);
   * circular icons are round (not stretched);
   * tap a corner icon and a map pinch: touches should land where you tap.
7. **If it looks right**, repeat steps 2–4 (start session, plug in, root is usually reused for free),
   then press **Make permanent**. Wait for `Permanent fullscreen patch installed`, then **Restore phone
   USB** and reconnect. Fullscreen now survives head-unit reboots.
8. **If it looks wrong**, start a session again and press **Revert to stock**. Then send the helper log
   (see [Troubleshooting](#troubleshooting)).

> While the phone is in gadget mode it **cannot** act as an Android Auto phone: the one USB port is
> occupied by the NCM gadget. That is why applying is always a two-step dance: gadget session → restore
> phone USB → reconnect as a normal phone.

![Simulated before/after comparison](docs/before-after-sim.webp)

*Simulated illustration: stock centred 1280×720 render with side bars (top) versus the true
full-width 1920×720 EightThree layout (bottom). Not an in-car photo.*

### What success should look like

On a 1920×720 MBUX panel, stock Android Auto/RemoteUI gives a clamped 1280-wide image. Just forcing
the 720P switch to 1920×720 still left the phone streaming 1280×720, which the head unit stretched
anamorphically. The fix keeps the 720P switch at 1920×720 **and** adds the hidden `[ScreenInfo1080]`
profile with `verticalMargin=360`, so Android Auto actually renders a 1920×720 active area inside a
1920×1080 frame; the 360 margin rows are cropped/ignored instead of being displayed as part of the
image. The test mode lets you check round icons, crisp text and accurate touches before writing.

---

## Read-only reconnaissance

While a car session is live, the **Car recon** card runs a fixed, strictly read-only command set over
the root channel: head-unit identity/kernel, network interfaces/routes/listeners, link and
vehicle-bus hints, process list, running systemd services/timers, mounts and config directory
listings. It never writes, restarts, remounts, kills or fires the exploit, and the output stays on
the phone (capped and shown in-app; **Copy** puts it on the clipboard). Use it to map what the head
unit exposes before considering any further platform tweaks.

---

## Experimental tuning

Once a car session is live, the **Tuning** card in the app exposes three reversible Android Auto
adjustments (stored on the phone in `/data/local/tmp/ntg6d.tune.json` and re-applied whenever the INIs
are patched):

* **Touch geometry** — switch `[TouchScreenInfo] tsWidth` between stock `1280×720` and `1920×720` to
  match the display. Verify taps and map pinch on the screen after changing.
* **AAC audio** — inserts/toggles `[Generic] enableAACSupport=true|false` (the AA library has an
  AAC-LC media sink path that stock config leaves unused). Verify media audio after changing.
* **UI density** — Compact `200/180`, Normal `240/200`, Large `280/220` for
  `density`/`actualDensity` across the screen profiles.

Each change writes the runtime INIs and `/opt` template, restarts RemoteUI, health-checks it, and
restores the previous tuning values and restarts RemoteUI again if it does not stay active. They are
marked experimental because they depend on the API 081 AA library behaviour and are not yet
field-tested; test one at a time and revert if anything looks or sounds wrong.

---

## Reverting

* **Test patch:** `Revert to stock` while the session is alive, or reboot the head unit. A bind mount
  does not survive a head-unit reboot.
* **Permanent patch:** start a session and press `Revert to stock`. RemoteUI is restored from
  `/var/opt/swmp/mbtk/fs/RemoteUI.orig`; INIs from the `ntg6_*.bak` files. The stock backups are kept,
  so revert can be repeated.
* **Phone side:** `Restore phone USB` returns the phone to stock Android USB in memory. A phone reboot
  does the same.

If the head unit's RemoteUI ever fails to start after a permanent write, the helper automatically
restores the backup before leaving the write path. If even the helper cannot reach the car, the
on-head-unit backups survive head-unit power cycles (root does not).

---

## Verification status

What was actually exercised while building this:

| Piece | Status |
| --- | --- |
| App build (Gradle 8.9, AGP 8.7.3, SDK 35) and install on the OnePlus 5T | **Tested** |
| App ↔ root helper local-socket protocol, UI states (idle, waiting, error, offline) | **Tested on the 5T** |
| Configfs NCM gadget (`ntg6`), `192.168.42.50/24` on `usb0`, Android ConnectivityService clearing the address and the keeper re-adding it | **Tested on the 5T** |
| `Restore phone USB` and automatic restore on timeout while keeping Wi-Fi ADB alive | **Tested on the 5T** (USB ADB and Wi-Fi ADB both came back, stock `g1` rebound) |
| `rui_helper` scan/patch on synthetic AArch64 ELF fixtures (stock, patched, idempotence) | **Tested offline** |
| PwnKit module format checks (no `DT_NEEDED`, no `GLIBC_*` refs, no GNU property notes) and launcher max `GLIBC_2.17` | **Tested offline** |
| Full exploit chain against a real NTG6 head unit (GCF `:2021` → uid 1013 → PwnKit → root channel `:4004`) | **Tested on the EQC** |
| Android Auto stream + INI change + hidden `[ScreenInfo1080]` profile on the real EQC / MBUX panel | **Tested with a Galaxy Z Fold8 plugged directly into the car** — true fullscreen, no stretch; test mode remains the safe first step for other phones/builds |

For a bench test without a car, start the helper with `NTG6_WAIT_SECONDS=8 tools/start-helper.sh`; a
session then times out and restores the phone automatically after 8 seconds.

## Limits and honesty

* **Android Auto support is verified on this specific NTG6 build (API 081) with a Galaxy Z Fold8.**
  The 1080p+margin approach relies on the hidden `[ScreenInfo1080]` branch inside that build's
  `libconn_aap.so` and on the patched 720P switch/window literals in its RemoteUI. Another firmware
  level could have a different layout; the helper refuses to patch a RemoteUI whose switch layout it
  does not recognise. Test mode exists for that reason, and a failed test is reversible.
* **Build gating.** RemoteUI differs between API/FreshUp levels. The helper finds the function by its
  log string and instruction pattern, not a hardcoded offset. It requires at least two adjacent
  `MOVZ` width/height pairs among `{960,1280,1920} × {540,704,720}` in that function. If the layout is
  different it refuses with `UNRECOGNISED` and writes nothing. It does not upload your RemoteUI.
* **CVE-2023-34404 / PwnKit may be patched** on newer firmware. Then the shell never arrives or
  escalation fails; the app reports the timeout/error and changes nothing on the head unit.
* **No root persistence.** The root channel is a transient `systemd-run` unit and disappears on
  head-unit power-off. After that, a cold/warm exploit fire is needed again. The helper never writes
  boot units or SSH keys.
* **No firmware restore image.** The toolkit's tested HU had no full restore path; backups cover the
  files this app touches, not the whole head unit.
* **Only the phone's USB role is swapped.** Do not use the phone's USB port for ADB while a session is
  active (Wi-Fi ADB stays up). The helper restores stock USB on exit/reboot.
* **Legal / authorised use.** This is for your own car. It uses public vulnerabilities and modifies
  your own head unit; it is not affiliated with Mercedes-Benz, MBLink, MBTools or Google. The
  third-party toolkit source and payloads are GPL-3.0; see [NOTICE](NOTICE).

---

## Troubleshooting

| Symptom | Likely cause / what to do |
| --- | --- |
| App says **Helper not running** | Phone rebooted, or daemon was killed. Run `tools/start-helper.sh`; keep Wi-Fi ADB connected. The card shows the exact command. |
| Stuck at **Waiting for the car…** | Wrong USB port (charge-only), display asleep, phone plugged in before pressing Start, or car USB not enumerating NCM. Try the media port, wake display, press **Stop & restore phone USB** and start again. |
| **No shell dialed back** | `:2021` service not present/asleep or CVE-2023-34404 patched. Confirm the phone is on the media port, display awake, API 081+. |
| **Privilege escalation did not yield full capabilities** | `pkexec`/PwnKit patched, or cold-path pivot failed. Logs include `/tmp/pk_proof.txt` excerpts. Nothing was written to RemoteUI. |
| **UNRECOGNISED** | RemoteUI layout differs from the three-profile switch. Nothing was written; please save the log (it names md5, size and the helper scan output) and add a scanner rule for that build. |
| RemoteUI does not stay active after apply | Helper auto-rolls back (`rollbackTest` / `rollbackPersist`). Check the log; reconnect and retry Revert if needed. |
| Error during persistence: root not writable | Device-explicit `/dev/mmcblk0p2` and plain `/` remounts both failed. Nothing written. |
| Phone not enumerating after a crash | `tools/start-helper.sh`, then in the app press **Restore phone USB**; or reboot the phone (USB gadget changes are in-memory only). |
| Car USB dead after session | Press **Restore phone USB**; stock `g1` is rebound and USB HAL restarted. If needed, reboot the phone. |

Logs live in the app's log card; the helper also appends to `/data/local/tmp/ntg6d.log` on the phone.
Fetch it with `adb -s <phone-ip>:5555 shell cat /data/local/tmp/ntg6d.log > ntg6d.log`.

---

## Project layout

```
app/                       Android app (Java, framework views only; no AndroidX)
  src/main/java/...        MainActivity, Ui, HelperClient
  src/main/assets/ntg6d    bundled copy of the phone helper
daemon/                    static Go root helper
  gadget.go                configfs NCM gadget + USB restore
  exploit.go               :2021 / reverse shell / PwnKit / root channel
  shell.go                 marker-framed shell + base64 push/pull
  hu.go                    inspect, INI patch, test/persist/revert
  assets/                  embedded PwnKit binaries, payloads, rui_helper
  assets/rui_helper.c      on-head-unit RemoteUI scanner/patcher source
  daemon_test.go           unit tests (INI patch, helper scan parser, shell round-trip)
tools/build.sh             rebuild assets + daemon + APK
tools/install.sh           adb install APK + start helper
tools/start-helper.sh      start/restart helper only
```

Run the Go tests with `cd daemon && go test ./...`.

---

## Credits and licence

* **MBUX-NTG6-Toolkit** by CyberNinjaNo9 and contributors (GPL-3.0): the USB gadget recipe, GCF
  payloads, PwnKit escalation chain, root-channel design and the CarPlay/Android Auto research that
  this app reimplements for the phone. `pwnkit_gconv.c`, the pivot scripts, the three `.nonl` payloads
  and `LICENSE` are taken from that project.
* **time4cs/mercedes-ntg6-hu6-research** contributors: public documentation of the display model,
  RemoteUI fields and the API 081 Android Auto configuration values.
* **rui_helper.c**, the Go daemon, the Android UI and the phone-side gadget/exploit controller are
  original to this project.

This project is licensed **GPL-3.0-or-later**, matching the toolkit. See [LICENSE](LICENSE) and
[NOTICE](NOTICE).
