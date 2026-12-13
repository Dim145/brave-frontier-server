#!/usr/bin/env bash
# Android emulator to test the game autonomously: install, launch, read the screen, taps.
# Exception to the "everything in Docker" rule: Docker Desktop has neither KVM nor binder, Android does not boot there.
# We use the host's Android SDK (ANDROID_HOME, by default ~/Library/Android/sdk).
#
#   scripts/emu.sh create              # creates the AVD (and installs the system image if it is missing)
#   scripts/emu.sh start [--window]    # starts the emulator (without a window by default), waits for the boot, runs prep
#   scripts/emu.sh prep                # Android animations off, no immersive-mode banner (once per emulator)
#   scripts/emu.sh install [APK]       # installs the patched APK (by default the emulator's one, 10.0.2.2)
#   scripts/emu.sh launch              # launches the game
#   scripts/emu.sh stop-app            # stops the game
#   scripts/emu.sh reset               # clears the game data on the emulator (files downloaded again)
#   scripts/emu.sh stop                # shuts the emulator down
#
# The screen as text (a full screenshot costs ~1,500 tokens and is read again on every later turn):
#   scripts/emu.sh read [TEXT] [--boxes] [--region X1,Y1,X2,Y2] [--from PNG]
#                                      # OCR of the screen: one "X,Y  text" line per text, X,Y = its centre
#                                      # in screen pixels, ready for tap; with TEXT, only the matching lines
#   scripts/emu.sh tap-text TEXT [N]   # taps the centre of the text matching TEXT (exact match first, Nth match)
#   scripts/emu.sh wait-text TEXT [S] [--gone]  # waits up to S seconds (60) until TEXT shows (or is gone)
#   scripts/emu.sh state               # is the game running, which window has the focus (ANR, system dialog)
#   scripts/emu.sh requests [SINCE]    # game requests the server answered since SINCE (2m), its warnings and
#                                      # errors (UTC times); server = container ${BF_STACK:-bf-dev}-bfserver-1
#   scripts/emu.sh logs [TAG ...]      # game log since the previous "logs" (then cleared), or the crashes
#   scripts/emu.sh crash               # crash buffer
#   scripts/emu.sh logcat              # raw game log (game process only)
#
# Pictures, only to judge a rendering (layout, colours, art); --from PNG works on a saved screenshot:
#   scripts/emu.sh shot [NAME] [--div N]             # screenshot at 1/N (3: 360x800, ~400 tokens) in data/emu/screens
#   scripts/emu.sh zoom X1 Y1 X2 Y2 [NAME] [--div N] # one region of the screen, at full resolution
#   scripts/emu.sh screen [NAME]       # full-resolution screenshot (to keep or show the user, not to read)
#
#   scripts/emu.sh tap X Y             # tap in screen pixels (1080x2400)
#   scripts/emu.sh swipe X1 Y1 X2 Y2 [ms] | text "abc" | key BACK
#   scripts/emu.sh adb ...             # any adb command to the emulator
#
# One emulator per session: BF_EMU_AVD=bf-<lot> BF_EMU_SERIAL=emulator-55NN (even port, free), and
# BF_STACK=bf-<lot> for "requests". adb (port 5037), OCR (Vision) and sips run outside the Claude Code sandbox.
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
TMP="$OUT/tmp/$SERIAL"   # one per emulator: several sessions run this script at the same time
OCR_BIN="$OUT/bin/bf-ocr"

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
    cmd_prep >/dev/null
    echo "emulator ready: $SERIAL"
}

cmd_prep() {
    # Android's own animations off (dialogs, activity changes): screens settle sooner for read and
    # wait-text. The game draws its own animations and does not use these settings.
    local key
    for key in window_animation_scale transition_animation_scale animator_duration_scale; do
        adb shell settings put global "$key" 0
    done
    # No "Viewing full screen" banner when the game launches (immersive mode).
    adb shell settings put secure immersive_mode_confirmations confirmed
    echo "emulator prepared ($SERIAL): animations off"
}

# Prints the path of a full-resolution screenshot: the saved PNG given (--from), or a fresh one.
screen_png() {
    if [[ -n "${1:-}" ]]; then
        [[ -f "$1" ]] || die "no file $1"
        echo "$1"
        return
    fi
    mkdir -p "$TMP"
    adb exec-out screencap -p > "$TMP/screen.png"
    [[ -s "$TMP/screen.png" ]] || die "empty screenshot (is $SERIAL started?)"
    echo "$TMP/screen.png"
}

# OCR of a PNG (scripts/emu/ocr.swift, macOS's Vision), built on first use or when its source changed.
ocr() {
    local src="$ROOT/scripts/emu/ocr.swift"
    if [[ ! -x "$OCR_BIN" || "$src" -nt "$OCR_BIN" ]]; then
        mkdir -p "$(dirname "$OCR_BIN")"
        echo "emu.sh: building $OCR_BIN (once)…" >&2
        xcrun swiftc -O "$src" -o "$OCR_BIN.$$" >&2 || die "cannot build the OCR tool (Xcode command-line tools)"
        mv "$OCR_BIN.$$" "$OCR_BIN"
    fi
    "$OCR_BIN" "$@"
}

# Line of the OCR output $1 that matches the text $2 (case ignored): exact matches first, then the
# texts that contain it; the Nth ($3, default 1) of them.
match_line() {
    awk -v t="$2" -v n="${3:-1}" '
        BEGIN { t = tolower(t) }
        { s = $0; sub(/^-?[0-9]+,-?[0-9]+  /, "", s); s = tolower(s)
          if (s == t) exact[++ne] = $0; else if (index(s, t)) part[++np] = $0 }
        END { if (n <= ne) print exact[n]; else if (n - ne <= np) print part[n - ne] }' <<<"$1"
}

cmd_read() {
    local from="" pattern="" opts=() img out
    while (($#)); do
        case $1 in
            --from)   from=$2; shift 2 ;;
            --boxes)  opts+=(--boxes); shift ;;
            --region) opts+=(--region "$2"); shift 2 ;;
            *)        pattern=$1; shift ;;
        esac
    done
    img=$(screen_png "$from")
    out=$(ocr "$img" ${opts[@]+"${opts[@]}"})
    if [[ -z "$pattern" ]]; then
        echo "${out:-(no text on screen)}"
    else
        grep -iF -- "$pattern" <<<"$out" || { echo "no text matching \"$pattern\" on screen" >&2; return 1; }
    fi
}

cmd_tap_text() {
    local text="${1:?tap-text TEXT [N]}" n="${2:-1}" img out line xy
    img=$(screen_png)
    out=$(ocr "$img")
    line=$(match_line "$out" "$text" "$n")
    if [[ -z "$line" ]]; then
        echo "\"$text\" is not on screen; text read:" >&2
        echo "${out:-(none)}" >&2
        return 1
    fi
    xy=${line%%  *}
    adb shell input tap "${xy%,*}" "${xy#*,}"
    echo "tapped \"${line#*  }\" at ($xy)"
}

cmd_wait_text() {
    local text="" timeout=60 gone=0 start=$SECONDS img out="" line=""
    while (($#)); do
        case $1 in
            --gone) gone=1; shift ;;
            *)      if [[ -z "$text" ]]; then text=$1; else timeout=$1; fi; shift ;;
        esac
    done
    [[ -n "$text" ]] || die "wait-text TEXT [SECONDS] [--gone]"
    while :; do
        img=$(screen_png)
        out=$(ocr "$img")
        line=$(match_line "$out" "$text")
        if ((gone)) && [[ -z "$line" ]]; then echo "\"$text\" gone after $((SECONDS - start)) s"; return 0; fi
        if ((!gone)) && [[ -n "$line" ]]; then echo "after $((SECONDS - start)) s: $line"; return 0; fi
        ((SECONDS - start < timeout)) || break
        sleep 2
    done
    if ((gone)); then
        echo "\"$text\" still on screen after $timeout s: $line" >&2
    else
        echo "\"$text\" not seen after $timeout s; text read last:" >&2
        echo "${out:-(none)}" >&2
    fi
    return 1
}

cmd_state() {
    local pid focus
    pid="$(adb shell pidof "$PKG" | tr -d '\r' || true)"
    focus="$(adb shell "dumpsys window | grep -m1 mCurrentFocus" | tr -d '\r' | sed 's/^ *//' || true)"
    if [[ -n "$pid" ]]; then echo "game: running (pid $pid)"; else echo "game: not running (see: scripts/emu.sh crash)"; fi
    echo "${focus:-mCurrentFocus: unknown}"
}

cmd_requests() {
    local since="${1:-2m}" c="${BF_STACK:-bf-dev}-bfserver-1"
    docker inspect "$c" >/dev/null 2>&1 || die "no container $c (BF_STACK=bf-<lot> for a test stack)"
    # One line per game request ("timing:" line of the gme controller), plus warnings, errors and
    # HTTP answers 4xx/5xx (files the client could not get, for instance).
    docker logs --since "$since" "$c" 2>&1 | awk '
        /msg="timing: / {
            match($0, /timing: [^"]*/); split(substr($0, RSTART + 8, RLENGTH - 8), f, " ")
            printf "%s %-26s %6d ms %8s B%s\n", substr($1, 17, 8), f[1], f[2] / 1000, f[4], (f[6] == "error" ? "  ERROR" : "")
            next }
        /level=(WARN|ERROR)/ || /msg=http .*status=[45]/ {
            m = $0; sub(/^time=[^ ]* /, "", m); print substr($1, 17, 8) " " substr(m, 1, 240) }'
}

cmd_logs() {
    local pid
    pid="$(adb shell pidof "$PKG" | tr -d '\r' || true)"
    if [[ -z "$pid" ]]; then
        echo "the game is not running; last crashes:"
        adb logcat -d -b crash | tail -n 60
    elif (($#)); then
        adb logcat -d -v brief --pid="$pid" -s "$@" | tail -n 80
    else
        adb logcat -d -v brief --pid="$pid" | tail -n 80
    fi
    adb logcat -c
}

cmd_shot() {
    local from="" name="" div=3 img file w
    while (($#)); do
        case $1 in
            --from) from=$2; shift 2 ;;
            --div)  div=$2; shift 2 ;;
            *)      name=$1; shift ;;
        esac
    done
    img=$(screen_png "$from")
    mkdir -p "$OUT/screens"
    file="$OUT/screens/${name:-$(date +%Y%m%d-%H%M%S)}.png"
    w=$(sips -g pixelWidth "$img" | awk '/pixelWidth/ { print $2 }')
    sips --resampleWidth $((w / div)) "$img" --out "$file" >/dev/null
    echo "$file  (1/$div: multiply its coordinates by $div for tap)"
}

cmd_zoom() {
    local from="" div=1 a=() img file x1 y1 x2 y2
    while (($#)); do
        case $1 in
            --from) from=$2; shift 2 ;;
            --div)  div=$2; shift 2 ;;
            *)      a+=("$1"); shift ;;
        esac
    done
    ((${#a[@]} >= 4)) || die "zoom X1 Y1 X2 Y2 [NAME] [--div N] [--from PNG]"
    x1=${a[0]} y1=${a[1]} x2=${a[2]} y2=${a[3]}
    ((x2 > x1 && y2 > y1)) || die "zoom: X2 > X1 and Y2 > Y1 expected"
    # Past ~700,000 pixels a region costs as much as a reduced full screen: halve it.
    if ((div == 1 && (x2 - x1) * (y2 - y1) > 700000)); then div=2; fi
    img=$(screen_png "$from")
    mkdir -p "$OUT/screens"
    file="$OUT/screens/${a[4]:-zoom-$(date +%Y%m%d-%H%M%S)}.png"
    sips -c $((y2 - y1)) $((x2 - x1)) --cropOffset "$y1" "$x1" "$img" --out "$file" >/dev/null
    if ((div > 1)); then sips --resampleWidth $(((x2 - x1) / div)) "$file" >/dev/null; fi
    echo "$file  (screen X = $x1 + x*$div, Y = $y1 + y*$div)"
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
    prep)      cmd_prep ;;
    read)      shift; cmd_read "$@" ;;
    tap-text)  shift; cmd_tap_text "$@" ;;
    wait-text) shift; cmd_wait_text "$@" ;;
    state)     cmd_state ;;
    requests)  shift; cmd_requests "$@" ;;
    logs)      shift; cmd_logs "$@" ;;
    crash)     adb logcat -d -b crash | tail -n 60 ;;
    shot)      shift; cmd_shot "$@" ;;
    zoom)      shift; cmd_zoom "$@" ;;
    screen)   shift; cmd_screen "$@" ;;
    tap)      shift; adb shell input tap "$@" ;;
    swipe)    shift; adb shell input swipe "$@" ;;
    text)     shift; adb shell input text "$(sed 's/ /%s/g' <<<"$*")" ;;
    key)      shift; adb shell input keyevent "KEYCODE_${1#KEYCODE_}" ;;
    logcat)   shift; cmd_logcat "$@" ;;
    adb)      shift; adb "$@" ;;
    *)        sed -n '2,/^set -euo/p' "$0" | sed '$d'; exit 1 ;;
esac
