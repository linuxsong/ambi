#!/usr/bin/env bash
# Exercise client protocols in the pinned sway image without a Vulkan surface.
set -euo pipefail
export AMBI_GPU_ERROR_DIALOG="${AMBI_GPU_ERROR_DIALOG:-0}"
cd "$(dirname "$0")/../.."
work=$(mktemp -d)
export XDG_RUNTIME_DIR="$work/runtime"
export WLR_BACKENDS=headless WLR_RENDERER=pixman
unset DISPLAY WAYLAND_DISPLAY WAYLAND_SOCKET
mkdir -m 700 "$XDG_RUNTIME_DIR"
client=()
if [[ $(id -u) == 0 ]]; then
  chmod 755 "$work"
  chown nobody:nogroup "$XDG_RUNTIME_DIR"
  client=(runuser -u nobody --)
fi
sway_pid= keyboard_pid= ime_pid=
cleanup() {
  for pid in "$ime_pid" "$keyboard_pid" "$sway_pid"; do
    if [[ -n $pid ]]; then
      kill "$pid" 2>/dev/null || true
      wait "$pid" 2>/dev/null || true
    fi
  done
  rm -rf "$work"
}
trap cleanup EXIT

printf 'output * resolution 1280x800\n' >"$work/sway.conf"
dpkg-query -W sway libwlroots-0.20 wtype libwayland-client0
sway --version
"${client[@]}" sway --config "$work/sway.conf" >"$work/sway.log" 2>&1 &
sway_pid=$!
for _ in {1..100}; do
  sockets=("$XDG_RUNTIME_DIR"/wayland-*)
  if [[ -S ${sockets[0]} ]]; then
    export WAYLAND_DISPLAY=${sockets[0]##*/}
    break
  fi
  kill -0 "$sway_pid" 2>/dev/null || break
  sleep .1
done
if [[ -z ${WAYLAND_DISPLAY:-} ]]; then
  cat "$work/sway.log" >&2
  exit 1
fi

# Keep a virtual keyboard attached so the compositor supplies real focus and serials.
"${client[@]}" wtype -s 600000 >"$work/keyboard.log" 2>&1 &
keyboard_pid=$!
for _ in {1..50}; do
  wayland-info >"$work/globals"
  grep -q 'capabilities:.*keyboard' "$work/globals" && break
  sleep .1
done
cat "$work/globals"
grep -q 'capabilities:.*keyboard' "$work/globals"
if grep -q "^interface: 'wp_fifo_manager_v1'," "$work/globals"; then
  echo 'Expected the pinned sway job to exercise the missing FIFO path' >&2
  exit 1
fi

strict_sway_test() {
  if ! "$@" 2>&1 | tee "$work/sway-test.log"; then
    return 1
  fi
  if grep -qE '^--- SKIP|^    --- SKIP|warning: no tests to run|\[no tests to run\]' "$work/sway-test.log"; then
    echo "wayland-sway-test: required tests skipped" >&2
    return 1
  fi
}

export AMBI_WAYLAND_TESTS=1 AMBI_WAYLAND_CLIPBOARD_TEST=1 AMBI_WAYLAND_TEST_COMPOSITOR=sway
if [[ ${AMBI_WAYLAND_REAL_IME:-0} == 1 ]]; then
  for tool in fcitx5 fcitx5-remote dbus-run-session; do command -v "$tool"; done
  export XDG_CONFIG_HOME="$XDG_RUNTIME_DIR/config" XDG_DATA_HOME="$XDG_RUNTIME_DIR/data" XDG_CACHE_HOME="$XDG_RUNTIME_DIR/cache"
  mkdir -p "$XDG_CONFIG_HOME/fcitx5" "$XDG_DATA_HOME/fcitx5/pinyin" "$XDG_CACHE_HOME"
  # Pin the first candidates the test expects (ni → 你, hao → 好): the
  # dictionary's candidate order changes between releases.
  printf 'ni,1=你\nhao,1=好\n' >"$XDG_DATA_HOME/fcitx5/pinyin/customphrase"
  cat >"$XDG_CONFIG_HOME/fcitx5/profile" <<'PROFILE'
[Groups/0]
Name=Default
Default Layout=us
DefaultIM=pinyin

[Groups/0/Items/0]
Name=keyboard-us
Layout=

[Groups/0/Items/1]
Name=pinyin
Layout=

[GroupOrder]
0=Default
PROFILE
  if [[ $(id -u) == 0 ]]; then
    chown -R nobody:nogroup "$XDG_CONFIG_HOME" "$XDG_DATA_HOME" "$XDG_CACHE_HOME"
  fi
  "${client[@]}" dbus-run-session -- bash -c '
    printf "%s" "$DBUS_SESSION_BUS_ADDRESS" > "$XDG_RUNTIME_DIR/fcitx-bus"
    exec env WAYLAND_DEBUG=client fcitx5 --disable xim
  ' >"$work/fcitx.log" 2>&1 &
  ime_pid=$!
  for _ in {1..100}; do
    if [[ -s "$XDG_RUNTIME_DIR/fcitx-bus" ]]; then
      export DBUS_SESSION_BUS_ADDRESS
      DBUS_SESSION_BUS_ADDRESS=$(cat "$XDG_RUNTIME_DIR/fcitx-bus")
      if "${client[@]}" fcitx5-remote >/dev/null 2>&1; then break; fi
    fi
    sleep .1
  done
  if ! "${client[@]}" fcitx5-remote >/dev/null 2>&1; then
    cat "$work/fcitx.log" >&2
    exit 1
  fi
  if ! strict_sway_test go test -tags ambi_wayland_test -count 1 -timeout 90s -v -run '^TestWaylandFcitxPinyin$' ./internal/platform/wayland/; then
    tail -80 "$work/fcitx.log" >&2
    exit 1
  fi
  grep -m1 'text_input_rectangle' "$work/fcitx.log"
  exit 0
fi
AMBI_WAYLAND_TEST_COMPOSITOR=sway strict_sway_test go test -tags ambi_wayland_test -count 1 -timeout 60s -v \
  -run '^Test(Wayland(Compositor(Clipboard|CursorShape|Activation|TextInput|Geometry)|ProductionRequiresFIFO)|ProtocolTablesMatchScanner)$' ./internal/platform/wayland/
grep -qE '^--- PASS: TestWaylandCompositorGeometry \(' "$work/sway-test.log" || {
  echo "wayland-sway-test: TestWaylandCompositorGeometry did not report PASS" >&2
  exit 1
}
if [[ -d ui ]]; then
  strict_sway_test go test -count 1 -timeout 60s -v -run '^TestLinuxBackendSelection$' ./ui/
else
  echo "wayland-sway-test: skipping ./ui/ TestLinuxBackendSelection (ui/ not present during next transition)"
fi
