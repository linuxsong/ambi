#!/usr/bin/env bash
# Run the same native X11 workloads on a baseline and the current checkout.
# Requires the dependencies of atspi-test.sh, benchstat and the pinned libraries.
# Usage: scripts/linux/atspi-bench.sh BASE [NEW_OUTPUT_DIRECTORY]
# ADR-009 repeat: AMBI_ATSPI_BENCH_CASES=C AMBI_ATSPI_BENCH_ITERATIONS=5000
# AMBI_ATSPI_BENCH_PATTERN='Input|Hover' scripts/linux/atspi-bench.sh BASE
set -euo pipefail
export AMBI_GPU_ERROR_DIALOG="${AMBI_GPU_ERROR_DIALOG:-0}"
cd "$(dirname "$0")/../.."

[[ $# == 1 || $# == 2 ]] || { echo "usage: $0 BASE [NEW_OUTPUT_DIRECTORY]" >&2; exit 2; }
for tool in git go benchstat dbus-run-session Xvfb xvfb-run xauth timeout; do
  command -v "$tool" >/dev/null || { echo "atspi-bench: $tool not installed" >&2; exit 2; }
done
/usr/bin/python3 -EB -c 'import gi; gi.require_version("Atspi", "2.0"); from gi.repository import Atspi'
[[ $(go env GOOS) == linux ]] || { echo "atspi-bench: Linux is required" >&2; exit 2; }
arch=$(go env GOARCH)
case "$(uname -m):$arch" in
  aarch64:arm64|x86_64:amd64) ;;
  *) echo "atspi-bench: build for the native amd64 or arm64 architecture" >&2; exit 2 ;;
esac
accesskit=${AMBI_ACCESSKIT_LIB:-$PWD/third_party/accesskit/linux-$arch/libaccesskit.so}
export AMBI_WGPU_LIB=${AMBI_WGPU_LIB:-$PWD/third_party/wgpu/linux-$arch/libwgpu_native.so}
[[ -r $accesskit ]] || { echo "atspi-bench: run scripts/fetch-accesskit.sh linux-$arch" >&2; exit 2; }
[[ -r $AMBI_WGPU_LIB ]] || { echo "atspi-bench: run scripts/fetch-wgpu.sh linux-$arch" >&2; exit 2; }
accesskit=$(realpath "$accesskit")
AMBI_WGPU_LIB=$(realpath "$AMBI_WGPU_LIB")
lavapipe=(/usr/share/vulkan/icd.d/lvp_icd*.json)
[[ ${#lavapipe[@]} == 1 && -r ${lavapipe[0]} ]] || { echo "atspi-bench: install the Mesa lavapipe ICD" >&2; exit 2; }
export VK_DRIVER_FILES=${lavapipe[0]} VK_ICD_FILENAMES=${lavapipe[0]}
export GSETTINGS_BACKEND=memory LC_ALL=C.UTF-8 CGO_ENABLED=0 GOMAXPROCS=2
unset AMBI_VERIFY_INCREMENTAL AMBI_VERIFY_NOTIFY GOGC GODEBUG

base=$(git rev-parse --verify "$1^{commit}")
candidate=$(git rev-parse HEAD)
if [[ $# == 2 ]]; then
  mkdir "$2"
  out=$(cd "$2" && pwd)
else
  out=$(mktemp -d)
fi
echo "atspi-bench: results in $out"
mkdir "$out/base-src"
git archive "$base" | tar -x -C "$out/base-src"
for file in internal/platform/x11/atspi_bench_linux.go ui/atspi_bench_linux_test.go; do
  cp "$file" "$out/base-src/$file"
done
go test -c -tags ambi_atspi_bench -o "$out/candidate.test" ./ui
go build -trimpath -buildvcs=false -o "$out/candidate-gallery" ./examples/gallery
(
  cd "$out/base-src"
  go test -c -tags ambi_atspi_bench -o "$out/base.test" ./ui
  go build -trimpath -buildvcs=false -o "$out/base-gallery" ./examples/gallery
)
{
  printf 'base %s\ncandidate %s\n' "$base" "$candidate"
  uname -a
  go version
  ldd --version | sed -n '1p'
  cat "${accesskit%/*}/VERSION"
  sha256sum "$accesskit" "$AMBI_WGPU_LIB"
  stat -c '%n %s bytes' "$out/base-gallery" "$out/candidate-gallery" "$accesskit"
  cat /proc/loadavg
} | tee "$out/environment.txt"

for scenario in ${AMBI_ATSPI_BENCH_CASES:-A B C D}; do
  case $scenario in
    A|B|C|D) ;;
    *) echo "atspi-bench: unknown case $scenario" >&2; exit 2 ;;
  esac
  cat /proc/loadavg >"$out/$scenario-load-before.txt"
  timeout --kill-after=5s 2h dbus-run-session -- xvfb-run -a -s '-screen 0 1280x800x24 -noreset' \
    /usr/bin/python3 -EuB scripts/linux/atspi-bench.py "$scenario" "$out" "$accesskit" \
    10 "${AMBI_ATSPI_BENCH_ITERATIONS:-30}" "${AMBI_ATSPI_BENCH_PATTERN:-.*}"
  benchstat base="$out/$scenario-base.txt" candidate="$out/$scenario-candidate.txt" | tee "$out/$scenario-benchstat.txt"
done
