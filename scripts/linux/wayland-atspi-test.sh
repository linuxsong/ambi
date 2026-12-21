#!/usr/bin/env bash
# Compare the real native Wayland Gallery to AT-SPI under Weston headless
# (1x full scenarios and 2x logical-coordinate scaling).
# Debian/Ubuntu: weston dbus-daemon dbus-session-bus-common at-spi2-core
# python3-gi gir1.2-atspi-2.0 mesa-vulkan-drivers libvulkan1
set -euo pipefail
export AMBI_GPU_ERROR_DIALOG="${AMBI_GPU_ERROR_DIALOG:-0}"
cd "$(dirname "$0")/../.."
if [[ ! -d examples/gallery ]]; then
  echo "wayland-atspi-test: skipping (examples/gallery not present during next transition)"
  exit 0
fi

for tool in go dbus-run-session weston timeout; do
  command -v "$tool" >/dev/null || { echo "wayland-atspi-test: $tool not installed" >&2; exit 2; }
done
/usr/bin/python3 -E -c 'import gi; gi.require_version("Atspi", "2.0"); from gi.repository import Atspi'
[[ $(go env GOOS) == linux ]] || { echo "wayland-atspi-test: requires Linux" >&2; exit 2; }
arch=$(go env GOARCH)
[[ $arch == amd64 || $arch == arm64 ]] || { echo "wayland-atspi-test: unsupported architecture $arch" >&2; exit 2; }

accesskit=${AMBI_ACCESSKIT_LIB:-$PWD/third_party/accesskit/linux-$arch/libaccesskit.so}
export AMBI_WGPU_LIB=${AMBI_WGPU_LIB:-$PWD/third_party/wgpu/linux-$arch/libwgpu_native.so}
[[ -f $accesskit && -r $accesskit ]] || { echo "wayland-atspi-test: fetch AccessKit with scripts/fetch-accesskit.sh linux-$arch" >&2; exit 2; }
[[ -f $AMBI_WGPU_LIB && -r $AMBI_WGPU_LIB ]] || { echo "wayland-atspi-test: fetch wgpu-native with scripts/fetch-wgpu.sh linux-$arch" >&2; exit 2; }
lavapipe=(/usr/share/vulkan/icd.d/lvp_icd*.json)
[[ ${#lavapipe[@]} == 1 && -r ${lavapipe[0]} ]] || { echo "wayland-atspi-test: expected one lavapipe ICD (mesa-vulkan-drivers)" >&2; exit 2; }
export VK_DRIVER_FILES=${lavapipe[0]} VK_ICD_FILENAMES=${lavapipe[0]}
# Keep IsEnabled changes inside the private bus launcher and prevent X11 fallback.
export LC_ALL=C.UTF-8 CGO_ENABLED=0 GSETTINGS_BACKEND=memory
unset DISPLAY WAYLAND_SOCKET

work=$(mktemp -d)
weston_pid=
stop_weston() {
  if [[ -n $weston_pid ]]; then
    kill "$weston_pid" 2>/dev/null || true
    wait "$weston_pid" 2>/dev/null || true
    weston_pid=
  fi
}
cleanup() { stop_weston; rm -rf "$work"; }
trap cleanup EXIT

go build -buildvcs=false -o "$work/gallery" ./examples/gallery

start_weston() {
  local scale=$1
  stop_weston
  export XDG_RUNTIME_DIR="$work/runtime-$scale" WAYLAND_DISPLAY="ambi-atspi-$scale"
  mkdir -m 700 -p "$XDG_RUNTIME_DIR"
  weston --backend=headless --renderer=pixman --width=1280 --height=800 --scale="$scale" --refresh-rate=60000 \
    --fake-seat --no-config --idle-time=0 --socket="$WAYLAND_DISPLAY" --log="$work/weston-$scale.log" &
  weston_pid=$!
  for _ in {1..200}; do
    [[ -S "$XDG_RUNTIME_DIR/$WAYLAND_DISPLAY" ]] && return 0
    if ! kill -0 "$weston_pid" 2>/dev/null; then
      cat "$work/weston-$scale.log" >&2
      return 1
    fi
    sleep 0.05
  done
  cat "$work/weston-$scale.log" >&2
  echo "wayland-atspi-test: timed out waiting for Weston scale=$scale" >&2
  return 1
}

run_scenario() {
  local scenario=$1
  local library=$accesskit
  if [[ $scenario == missing-library ]]; then
    library="$work/missing/libaccesskit.so"
  fi
  timeout --kill-after=5s 120s dbus-run-session -- \
    /usr/bin/python3 -EuB scripts/linux/atspi-tree-test.py --backend wayland "$scenario" "$work/gallery" "$library"
}

start_weston 1
for scenario in external-tree missing-library disabled-bus disabled-env; do
  run_scenario "$scenario"
done

start_weston 2
run_scenario external-tree
