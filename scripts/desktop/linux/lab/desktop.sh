#!/bin/bash
# A small desktop for one person in the lab: a screen, a window manager, a tray
# and notifications. Runs as that person. With "bare" there is only the screen
# and the window manager, as in a session that offers nothing else.
set -eu
export XDG_RUNTIME_DIR="/tmp/desktop-$UID" DISPLAY=":$UID"
rm -rf "$XDG_RUNTIME_DIR"
mkdir -m 700 "$XDG_RUNTIME_DIR"
cd "$XDG_RUNTIME_DIR"
export DBUS_SESSION_BUS_ADDRESS="unix:path=$XDG_RUNTIME_DIR/bus"
dbus-daemon --session --address="$DBUS_SESSION_BUS_ADDRESS" --nofork --nopidfile >/dev/null 2>&1 &
Xvfb "$DISPLAY" -screen 0 1440x960x24 -nolisten tcp >/dev/null 2>&1 &
until xdotool getdisplaygeometry >/dev/null 2>&1; do sleep 0.1; done
openbox >/dev/null 2>&1 &
if [ "${1:-}" != bare ]; then
  mkfifo orders
  python3 -u /opt/images/desktop_services.py --follow <> orders > tray.log 2>&1 &
  until grep -q ready tray.log; do sleep 0.1; done
fi
touch ready
