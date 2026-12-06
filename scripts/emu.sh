#!/usr/bin/env bash
# Android emulator to test the game autonomously: install, launch, screenshots, taps.
# Exception to the "everything in Docker" rule: Docker Desktop has neither KVM nor binder, Android does not boot there.
# We use the host's Android SDK (ANDROID_HOME, by default ~/Library/Android/sdk).
#
#   scripts/emu.sh create              # creates the AVD (and installs the system image if it is missing)
#   scripts/emu.sh start [--window]    # starts the emulator (without a window by default) and waits for the boot to finish
#   scripts/emu.sh install [APK]       # installs the patched APK (by default the emulator's one, 10.0.2.2)
#   scripts/emu.sh launch              # launches the game
#   scripts/emu.sh stop-app            # stops the game
#   scripts/emu.sh reset               # clears the game data on the emulator (files downloaded again)
#   scripts/emu.sh screen [nom]        # screenshot into data/emu/screens/<nom>.png (prints the path)
#   scripts/emu.sh tap X Y             # tap in screen pixels (1080x2400)
#   scripts/emu.sh swipe X1 Y1 X2 Y2 [ms] | text "abc" | key BACK
#   scripts/emu.sh logcat              # game log (game process only)
#   scripts/emu.sh stop                # shuts the emulator down
#   scripts/emu.sh adb ...             # any adb command to the emulator
#
# The emulator has its own APK, patched to 10.0.2.2:9960 (the Mac as seen from the emulator):
#   scripts/tools.sh bash scripts/patch-apk.sh "Brave+Frontier_2.19.6.0_APKPure.apk" 10.0.2.2:9960
set -euo pipefail

ROOT="$(cd "$(dirname "$0")/.." && pwd)"
SDK="${ANDROID_HOME:-$HOME/Library/Android/sdk}"
AVD="${BF_EMU_AVD:-bf-test}"
IMAGE="${BF_EMU_IMAGE:-system-images;android-36;google_apis;arm64-v8a}"
SERIAL="${BF_EMU_SERIAL:-emulator-5554}"
PKG="${BF_PKG:-sg.gumi.bravefrontdev}"
OUT="$ROOT/data/emu"

adb() { "$SDK/platform-tools/adb" -s "$SERIAL" "$@"; }

die() { echo "emu.sh: $*" >&2; exit 1; }

# Replaces or adds a key in a .ini file (portable, without sed -i).
set_ini() {
    local file=$1 key=$2 value=$3
    { grep -v "^${key}=" "$file" || true; echo "${key}=${value}"; } > "$file.tmp"
    mv "$file.tmp" "$file"
}

booted() { [[ "$(adb shell getprop sys.boot_completed 2>/dev/null | tr -d '\r')" == "1" ]]; }

cmd_create() {
    [[ -x "$SDK/cmdline-tools/latest/bin/avdmanager" ]] \
        || die "Android SDK not found in $SDK (install \"Android SDK Command-line Tools\")"
    local img_dir
    img_dir="$SDK/$(tr ';' '/' <<<"$IMAGE")"
    if [[ ! -d "$img_dir" || ! -x "$SDK/emulator/emulator" ]]; then
        "$SDK/cmdline-tools/latest/bin/sdkmanager" "$IMAGE" "emulator" "platform-tools"
    fi
    echo no | "$SDK/cmdline-tools/latest/bin/avdmanager" create avd -n "$AVD" -k "$IMAGE" -d pixel_7 --force
    local ini="$HOME/.android/avd/$AVD.avd/config.ini"
    set_ini "$ini" hw.ramSize 4096
    set_ini "$ini" disk.dataPartition.size 8G   # the game assets weigh several hundred MB
    set_ini "$ini" hw.keyboard yes              # "scripts/emu.sh text" and the Mac keyboard
    set_ini "$ini" hw.gpu.enabled yes
    set_ini "$ini" hw.gpu.mode swiftshader_indirect
    echo "AVD $AVD ready: $ini"
}

cmd_start() {
    if booted; then echo "emulator already started ($SERIAL)"; return; fi
    local window=(-no-window)
    [[ "${1:-}" == "--window" ]] && window=()
    mkdir -p "$OUT"
    # -no-snapshot: cold boot every time (~20 s, ~45 s the 1st time), but the state is always known.
    # -port follows BF_EMU_SERIAL: two AVDs started at the same time each keep their number
    # (otherwise the second takes the next free port and this script talks to the first).
    nohup "$SDK/emulator/emulator" -avd "$AVD" -port "${SERIAL#emulator-}" "${window[@]}" \
        -no-audio -no-boot-anim -no-snapshot > "$OUT/emulator-$AVD.log" 2>&1 &
    local pid=$!
    echo "starting $AVD (log: data/emu/emulator-$AVD.log)…"
    for _ in $(seq 1 180); do
        booted && break
        kill -0 "$pid" 2>/dev/null || die "the emulator stopped (see data/emu/emulator-$AVD.log)"
        sleep 1
    done
    booted || die "boot not finished after 180 s (see data/emu/emulator-$AVD.log)"
    # No "Viewing full screen" banner when the game launches (immersive mode).
    adb shell settings put secure immersive_mode_confirmations confirmed
    echo "emulator ready: $SERIAL"
}

cmd_install() {
    local apk="${1:-}"
    if [[ -z "$apk" ]]; then
        # Preferably the emulator's APK (10.0.2.2: the Mac as seen from the emulator, stable even
        # if the Mac's IP changes), otherwise the most recent one.
        apk="$(ls -t "$ROOT"/data/out/bf-dev-10-0-2-2-*.apk "$ROOT"/data/out/*.apk 2>/dev/null | head -n 1 || true)"
        [[ -n "$apk" ]] || die "no APK in data/out (see scripts/patch-apk.sh)"
    fi
    echo "installing $apk"
    # -g grants the permissions in advance ("Phone", for the game's login id).
    adb install -r -g "$apk"
}

cmd_screen() {
    mkdir -p "$OUT/screens"
    local file="$OUT/screens/${1:-$(date +%Y%m%d-%H%M%S)}.png"
    adb exec-out screencap -p > "$file"
    echo "$file"
}

cmd_logcat() {
    local pid
    pid="$(adb shell pidof "$PKG" | tr -d '\r' || true)"
    [[ -n "$pid" ]] || die "the game is not running"
    adb logcat --pid="$pid" "$@"
}

case "${1:-}" in
    create)   shift; cmd_create "$@" ;;
    start)    shift; cmd_start "$@" ;;
    stop)     adb emu kill ;;
    install)  shift; cmd_install "$@" ;;
    launch)   adb shell monkey -p "$PKG" -c android.intent.category.LAUNCHER 1 >/dev/null 2>&1
              echo "game launched ($PKG)" ;;
    stop-app) adb shell am force-stop "$PKG" ;;
    reset)    adb shell pm clear "$PKG" ;;
    screen)   shift; cmd_screen "$@" ;;
    tap)      shift; adb shell input tap "$@" ;;
    swipe)    shift; adb shell input swipe "$@" ;;
    text)     shift; adb shell input text "$(sed 's/ /%s/g' <<<"$*")" ;;
    key)      shift; adb shell input keyevent "KEYCODE_${1#KEYCODE_}" ;;
    logcat)   shift; cmd_logcat "$@" ;;
    adb)      shift; adb "$@" ;;
    *)        sed -n '2,/^set -euo/p' "$0" | sed '$d'; exit 1 ;;
esac
