#!/usr/bin/env bash
# Compare the real X11 Gallery to AT-SPI in three isolated sessions.
# Debian/Ubuntu: xvfb xauth x11-utils libxtst6 dbus-daemon dbus-session-bus-common
# at-spi2-core python3-gi gir1.2-atspi-2.0 mesa-vulkan-drivers libvulkan1
set -euo pipefail
export AMBI_GPU_ERROR_DIALOG="${AMBI_GPU_ERROR_DIALOG:-0}"
cd "$(dirname "$0")/../.."
if [[ ! -d examples/gallery ]]; then
  echo "atspi-test: skipping (examples/gallery not present during next transition)"
  exit 0
fi

for tool in go dbus-run-session Xvfb xvfb-run xauth xwininfo timeout; do
  command -v "$tool" >/dev/null || { echo "atspi-test: $tool not installed" >&2; exit 2; }
done
/usr/bin/python3 -E -c 'import gi; gi.require_version("Atspi", "2.0"); from gi.repository import Atspi'
[[ $(go env GOOS) == linux ]] || { echo "atspi-test: requires Linux" >&2; exit 2; }
arch=$(go env GOARCH)
[[ $arch == amd64 || $arch == arm64 ]] || { echo "atspi-test: unsupported architecture $arch" >&2; exit 2; }

accesskit=${AMBI_ACCESSKIT_LIB:-$PWD/third_party/accesskit/linux-$arch/libaccesskit.so}
export AMBI_WGPU_LIB=${AMBI_WGPU_LIB:-$PWD/third_party/wgpu/linux-$arch/libwgpu_native.so}
[[ -f $accesskit && -r $accesskit ]] || { echo "atspi-test: fetch AccessKit with scripts/fetch-accesskit.sh linux-$arch" >&2; exit 2; }
[[ -f $AMBI_WGPU_LIB && -r $AMBI_WGPU_LIB ]] || { echo "atspi-test: fetch wgpu-native with scripts/fetch-wgpu.sh linux-$arch" >&2; exit 2; }
lavapipe=(/usr/share/vulkan/icd.d/lvp_icd*.json)
[[ ${#lavapipe[@]} == 1 && -r ${lavapipe[0]} ]] || { echo "atspi-test: expected one lavapipe ICD (mesa-vulkan-drivers)" >&2; exit 2; }
export VK_DRIVER_FILES=${lavapipe[0]} VK_ICD_FILENAMES=${lavapipe[0]}
# Keep IsEnabled changes inside the private bus launcher, including local runs.
export LC_ALL=C.UTF-8 CGO_ENABLED=0 GSETTINGS_BACKEND=memory

work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
go build -buildvcs=false -o "$work/gallery" ./examples/gallery
for scenario in external-tree missing-library disabled-bus; do
  library=$accesskit
  if [[ $scenario == missing-library ]]; then
    library="$work/missing/libaccesskit.so"
  fi
  timeout --kill-after=5s 120s dbus-run-session -- xvfb-run -a -s '-screen 0 1280x800x24 -noreset' \
    /usr/bin/python3 -EuB scripts/linux/atspi-tree-test.py "$scenario" "$work/gallery" "$library"
done
