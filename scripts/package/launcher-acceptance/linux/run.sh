#!/usr/bin/env bash
# Real GTK tray acceptance on two disposable RandR outputs. No user display edits.
set -euo pipefail
native=$(realpath "$1")
evidence=$(realpath -m "$2")
script_dir=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)
mkdir -p "$evidence"
for tool in Xorg openbox xrandr xauth xdpyinfo xdotool xwininfo xprop dbus-run-session python3 import; do
  command -v "$tool" >/dev/null || { echo "Missing acceptance dependency: $tool" >&2; exit 1; }
done
runtime=$(mktemp -d /tmp/aih-tray-display-XXXXXX)
display_pid=
wm_pid=
cleanup() {
  if [ -n "$wm_pid" ]; then kill "$wm_pid" 2>/dev/null || true; wait "$wm_pid" 2>/dev/null || true; fi
  if [ -n "$display_pid" ]; then kill "$display_pid" 2>/dev/null || true; wait "$display_pid" 2>/dev/null || true; fi
  rm -rf -- "$runtime"
}
trap cleanup EXIT
display_number=
for candidate in $(seq 90 190); do
  if [ ! -S "/tmp/.X11-unix/X$candidate" ] && [ ! -e "/tmp/.X$candidate-lock" ]; then
    display_number=$candidate
    break
  fi
done
[ -n "$display_number" ] || { echo "No unused acceptance display" >&2; exit 1; }
export DISPLAY=":$display_number" XAUTHORITY="$runtime/Xauthority"
export XDG_RUNTIME_DIR="$runtime" XDG_CURRENT_DESKTOP=AIH_ACCEPTANCE XDG_SESSION_TYPE=x11
unset WAYLAND_DISPLAY
touch "$XAUTHORITY"
xauth -f "$XAUTHORITY" add "$DISPLAY" . "$(python3 -c 'import secrets; print(secrets.token_hex(16))')"
cat > "$runtime/xorg.conf" <<'CONF'
Section "ServerFlags"
 Option "AutoAddDevices" "false"
 Option "AutoEnableDevices" "false"
 Option "DontVTSwitch" "true"
 Option "AllowMouseOpenFail" "true"
EndSection
Section "Device"
 Identifier "Dummy"
 Driver "dummy"
 VideoRam 256000
EndSection
Section "Monitor"
 Identifier "Monitor"
 HorizSync 5.0-1000.0
 VertRefresh 5.0-200.0
 Modeline "1920x1080" 148.50 1920 2008 2052 2200 1080 1084 1089 1125 +HSync +VSync
EndSection
Section "Screen"
 Identifier "Screen"
 Device "Dummy"
 Monitor "Monitor"
 DefaultDepth 24
 SubSection "Display"
  Depth 24
  Modes "1920x1080"
  Virtual 3840 2160
 EndSubSection
EndSection
CONF
xorg_args=()
if [ -n "${AIH_ACCEPTANCE_XORG_MODULE_PATH:-}" ]; then
  xorg_args+=(-modulepath "$AIH_ACCEPTANCE_XORG_MODULE_PATH")
fi
Xorg "$DISPLAY" "${xorg_args[@]}" -config "$runtime/xorg.conf" -logfile "$evidence/Xorg.log" \
  -nolisten tcp -noreset -auth "$XAUTHORITY" >"$evidence/display.log" 2>&1 &
display_pid=$!
for attempt in $(seq 1 100); do
  if xdpyinfo >/dev/null 2>&1; then break; fi
  kill -0 "$display_pid" 2>/dev/null || { cat "$evidence/display.log"; exit 1; }
  sleep 0.1
done
xdpyinfo >/dev/null
xrandr --addmode DUMMY1 1920x1080
xrandr --output DUMMY0 --mode 1920x1080 --pos 0x0 \
       --output DUMMY1 --mode 1920x1080 --pos 1920x0 --primary
xrandr --listmonitors | tee "$evidence/monitors.log"
openbox >"$evidence/window-manager.log" 2>&1 &
wm_pid=$!
for attempt in $(seq 1 100); do
  if [[ $(xprop -root _NET_SUPPORTING_WM_CHECK 2>/dev/null) == *"window id"* ]]; then break; fi
  kill -0 "$wm_pid" 2>/dev/null || { cat "$evidence/window-manager.log"; exit 1; }
  sleep 0.1
done
for scale in 1 2 3; do
  dbus-run-session -- python3 "$script_dir/tray-acceptance.py" --native "$native" \
    --evidence "$evidence" --scale "$scale" --expect-monitors 2 \
    --disposable-display "$DISPLAY" 2>&1 | tee "$evidence/scale-$scale.log"
done
echo "PASS native GTK tray: two monitors, 100/200/300 percent, focus, keyboard and quit"
