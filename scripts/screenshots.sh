#!/usr/bin/env bash
# Regenerates the README images in docs/ from a real run of camwatch.
#
#   scripts/screenshots.sh [path/to/camwatch]
#
# It starts a throwaway X session (Xvfb with i3, i3bar and i3blocks, plus
# dunst and rofi with your own themes) on a private D-Bus session bus. Then
# a throwaway Chromium profile opens the camera and microphone through a
# local test page. The page never shows the video, and Chromium sits on a
# workspace that is never on screen.
#
# The camera light comes on for several seconds, and a camwatch already
# running on your real desktop will notice too: that is the point of it.
#
# Needs Xvfb, i3, i3blocks, dunst, rofi, xdotool, chromium, feh, python3,
# ImageMagick and ffmpeg.

set -euo pipefail

# Notifications must reach the session's own dunst, not your desktop's.
if [ -z "${CAMWATCH_SHOTS_BUS:-}" ]; then
    CAMWATCH_SHOTS_BUS=1 exec dbus-run-session -- "$0" "$@"
fi

# TRACE=1 traces the session for debugging.
[ -n "${TRACE:-}" ] && set -x

ROOT=$(cd "$(dirname "$0")/.." && pwd)
CAMWATCH=$(realpath "${1:-$ROOT/camwatch}")
OUT=$ROOT/docs
WORK=$(mktemp -d)
W=1600
H=900
pids=()
chrome_pid=

# The session must not reach your desktop's i3 (or a Wayland compositor).
unset I3SOCK WAYLAND_DISPLAY

stop_chromium() {
    if [ -n "$chrome_pid" ]; then
        kill "$chrome_pid" 2>/dev/null || true
        wait "$chrome_pid" 2>/dev/null || true
        chrome_pid=
    fi
}

cleanup() {
    set +e
    stop_chromium
    for pid in "${pids[@]}"; do
        kill "$pid" 2>/dev/null
    done
    wait 2>/dev/null
    rm -rf "$WORK"
}
trap cleanup EXIT
trap 'exit 130' INT TERM

start() {
    "$@" &
    pids+=($!)
}

# wait_for <description> <seconds> <command...>: retries until it succeeds.
wait_for() {
    local desc=$1 secs=$2
    shift 2
    local end=$((SECONDS + secs))
    until "$@" >/dev/null 2>&1; do
        if [ "$SECONDS" -ge "$end" ]; then
            echo "timed out: $desc" >&2
            exit 1
        fi
        sleep 0.2
    done
}

status_idle() { [ -z "$("$CAMWATCH" status --plain)" ]; }

# --- The session -----------------------------------------------------------

exec 5>"$WORK/display"
start Xvfb -displayfd 5 -screen 0 "${W}x${H}x24" -nolisten tcp
wait_for "Xvfb" 10 test -s "$WORK/display"
DISPLAY=":$(cat "$WORK/display")"
export DISPLAY
exec 5>&-


cat >"$WORK/i3blocks.conf" <<EOF
markup=pango
separator=false
separator_block_width=16

[camwatch]
command=$CAMWATCH watch
interval=persist

[volume]
full_text=$(printf '') 45%

[battery]
full_text=$(printf '') 87%

[time]
full_text=Sat Nov 28  9:41 AM

[pad]
full_text=" "
EOF

cat >"$WORK/i3.conf" <<EOF
font pango:Noto Sans Medium 10
default_border pixel 1
assign [class="(?i)chromium"] 9
bar {
    font pango:Noto Sans Medium 11
    status_command i3blocks -c $WORK/i3blocks.conf
    position bottom
    tray_output none
    colors {
        separator          #e345ff
        background         #000000
        statusline         #ffffff
        focused_workspace  #8b8b8b #b0b5bd #383c4a
        active_workspace   #5294e2 #8b8b8b #383c4a
        inactive_workspace #383c4a #383c4a #b0b5bd
        urgent_workspace   #e53935 #e53935 #ffffff
    }
}
EOF

start dunst
start i3 -c "$WORK/i3.conf"
wait_for "i3bar" 15 xdotool search --class i3bar
# The wallpaper goes on after i3, which repaints the root window as it
# starts. Lighter towards the bottom, so the black bar stands out.
magick -size "${W}x${H}" gradient:'#0b0e14'-'#242c3c' "$WORK/bg.png"
feh --no-fehbg --bg-fill "$WORK/bg.png"
wait_for "camwatch in the bar" 15 pgrep -f "^$CAMWATCH watch"
sleep 1

# --- A browser "call" ----------------------------------------------------------

mkdir -p "$WORK/page"
cat >"$WORK/page/index.html" <<'EOF'
<!doctype html>
<title>call</title>
<p id="state">starting</p>
<script>
  // Hold the camera and microphone; never render the video.
  navigator.mediaDevices.getUserMedia({ video: true, audio: true })
    .then((s) => { window.stream = s; state.textContent = "live"; })
    .catch((e) => { state.textContent = "error: " + e; });
</script>
EOF
port=$(python3 -c 'import socket; s = socket.socket(); s.bind(("127.0.0.1", 0)); print(s.getsockname()[1])')
start python3 -m http.server --bind 127.0.0.1 --directory "$WORK/page" "$port"
wait_for "test page" 10 python3 -c "import urllib.request; urllib.request.urlopen('http://127.0.0.1:$port/')"

start_chromium() {
    # A private config dir keeps your chromium-flags.conf out of it.
    XDG_CONFIG_HOME="$WORK/xdg" chromium \
        --user-data-dir="$WORK/chrome" --ozone-platform=x11 \
        --no-first-run --no-default-browser-check --password-store=basic \
        --disable-gpu --use-fake-ui-for-media-stream \
        --app="http://127.0.0.1:$port/" >"$WORK/chromium.log" 2>&1 &
    chrome_pid=$!
    wait_for "Chromium on the camera and microphone" 30 \
        sh -c "'$CAMWATCH' status --plain | grep -q CAM && '$CAMWATCH' status --plain | grep -q MIC"
}

shot() { import -window root -strip "$WORK/$1.png"; }

# --- The demo GIF and the bar -------------------------------------------------

# The bottom-right corner: the status line, and dunst above it.
GW=660
GH=300
start ffmpeg -loglevel error -f x11grab -framerate 15 -video_size "${GW}x${GH}" \
    -i "$DISPLAY+$((W - GW)),$((H - GH))" -c:v ffv1 -y "$WORK/demo.mkv"
rec_pid=${pids[-1]}
sleep 1.5
start_chromium
sleep 3.5
shot live
stop_chromium
wait_for "idle again" 15 status_idle
sleep 2.5
kill -INT "$rec_pid"
wait "$rec_pid" 2>/dev/null || true

mkdir -p "$OUT"
magick "$WORK/live.png" -crop "${GW}x${GH}+$((W - GW))+$((H - GH))" +repage -strip -define png:exclude-chunks=date,time "$OUT/notifications.png"
ffmpeg -loglevel error -i "$WORK/demo.mkv" \
    -vf "fps=12,split[a][b];[a]palettegen=stats_mode=diff[p];[b][p]paletteuse=dither=bayer:bayer_scale=4" \
    -loop 0 -y "$OUT/demo.gif"

# --- The menu ---------------------------------------------------------------

start_chromium
sleep 1
"$CAMWATCH" menu &
menu_pid=$!
wait_for "rofi" 10 xdotool search --class rofi
sleep 0.5
import -window "$(xdotool search --class rofi | head -1)" -strip "$OUT/menu.png"
xdotool key Return
sleep 0.8
import -window "$(xdotool search --class rofi | head -1)" -strip "$OUT/menu-details.png"
xdotool key Escape
wait "$menu_pid" 2>/dev/null || true
stop_chromium

echo "wrote:"
ls -l "$OUT"
