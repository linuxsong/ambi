#!/usr/bin/env bash
# Automated headless Orca acceptance runner for ADR-031 stage 3.
# Runs real GNOME Shell (headless Wayland + XWayland) or X11 (Xvfb + Openbox)
# with a real Orca screen reader process (speech-dispatcher dummy module) and
# captures live SPEECH OUTPUT alongside external AT-SPI checks.
set -euo pipefail
export AMBI_GPU_ERROR_DIALOG="${AMBI_GPU_ERROR_DIALOG:-0}"

repo_root=$(cd "$(dirname "$0")/../.." && pwd)
cd "$repo_root"

session="gnome-both"
cand_dir=""
base_dir=""
base_ref="29a44934f25face164cd8e4e827a2277b24a1885"
report_dir=""
rounds=1

usage() {
  cat <<'EOF'
Usage: scripts/linux/orca-accept.sh [options]

Options:
  --session <mode>     gnome-wayland | gnome-xwayland | gnome-both | x11 (default: gnome-both)
  --cand-dir <dir>     Prebuilt candidate directory containing gallery, ambi-agent,
                       libwgpu_native.so, libaccesskit.so, ACCESSKIT_VERSION
  --base-dir <dir>     Prebuilt baseline directory containing gallery, libwgpu_native.so
  --base-ref <ref>     Git ref for baseline when --base-dir is omitted (default: 29a44934...)
  --report-dir <dir>   Output directory for JSON/Markdown reports (default: mktemp -d)
  --rounds <n>         Number of full rounds to execute (default: 1)
  -h, --help           Show this help
EOF
}

while [[ $# -gt 0 ]]; do
  case $1 in
    --session) session=$2; shift 2 ;;
    --cand-dir) cand_dir=$2; shift 2 ;;
    --base-dir) base_dir=$2; shift 2 ;;
    --base-ref) base_ref=$2; shift 2 ;;
    --report-dir) report_dir=$2; shift 2 ;;
    --rounds) rounds=$2; shift 2 ;;
    -h|--help) usage; exit 0 ;;
    *) echo "orca-accept: unknown option $1" >&2; usage >&2; exit 2 ;;
  esac
done

case $session in
  gnome-wayland|gnome-xwayland|gnome-both|x11) ;;
  *) echo "orca-accept: unsupported --session $session" >&2; exit 2 ;;
esac

for tool in dbus-run-session orca speech-dispatcher python3 timeout; do
  command -v "$tool" >/dev/null || { echo "orca-accept: missing required tool: $tool" >&2; exit 2; }
done
if [[ $session == x11 ]]; then
  for tool in Xvfb openbox xdotool xprop; do
    command -v "$tool" >/dev/null || { echo "orca-accept: missing required X11 tool: $tool" >&2; exit 2; }
  done
else
  for tool in gnome-shell xdotool xprop; do
    command -v "$tool" >/dev/null || { echo "orca-accept: missing required GNOME tool: $tool" >&2; exit 2; }
  done
fi
/usr/bin/python3 -E -c 'import gi; gi.require_version("Atspi", "2.0"); from gi.repository import Atspi, Gio, GLib'

lavapipe=(/usr/share/vulkan/icd.d/lvp_icd*.json)
[[ ${#lavapipe[@]} -ge 1 && -r ${lavapipe[0]} ]] || { echo "orca-accept: lavapipe ICD not found (install mesa-vulkan-drivers)" >&2; exit 2; }
export VK_DRIVER_FILES=${lavapipe[0]} VK_ICD_FILENAMES=${lavapipe[0]}
export LC_ALL=C.UTF-8 LANG=C.UTF-8

work=$(mktemp -d)
cleanup() { rm -rf "$work"; }
trap cleanup EXIT

if [[ -z $report_dir ]]; then
  report_dir="$work/reports"
fi
mkdir -p "$report_dir"

build_if_needed() {
  local arch
  case $(uname -m) in
    x86_64|amd64) arch=amd64 ;;
    aarch64|arm64) arch=arm64 ;;
    *) echo "orca-accept: unsupported host arch $(uname -m)" >&2; exit 2 ;;
  esac

  if [[ -z $cand_dir ]]; then
    command -v go >/dev/null || { echo "orca-accept: --cand-dir omitted and go is not installed" >&2; exit 2; }
    local accesskit="$repo_root/third_party/accesskit/linux-$arch/libaccesskit.so"
    local accesskit_ver="$repo_root/third_party/accesskit/linux-$arch/VERSION"
    local wgpu="$repo_root/third_party/wgpu/linux-$arch/libwgpu_native.so"
    [[ -r $accesskit ]] || { echo "orca-accept: fetch AccessKit with scripts/fetch-accesskit.sh linux-$arch" >&2; exit 2; }
    [[ -r $wgpu ]] || { echo "orca-accept: fetch wgpu with scripts/fetch-wgpu.sh linux-$arch" >&2; exit 2; }
    cand_dir="$work/cand"
    mkdir -p "$cand_dir"
    CGO_ENABLED=0 go build -buildvcs=false -o "$cand_dir/gallery" ./examples/gallery
    CGO_ENABLED=0 go build -buildvcs=false -o "$cand_dir/ambi-agent" ./cmd/ambi-agent
    cp "$wgpu" "$cand_dir/libwgpu_native.so"
    cp "$accesskit" "$cand_dir/libaccesskit.so"
    [[ -r $accesskit_ver ]] && cp "$accesskit_ver" "$cand_dir/ACCESSKIT_VERSION"
  fi

  if [[ -z $base_dir ]]; then
    command -v go >/dev/null || { echo "orca-accept: --base-dir omitted and go is not installed" >&2; exit 2; }
    local wgpu="$repo_root/third_party/wgpu/linux-$arch/libwgpu_native.so"
    [[ -r $wgpu ]] || { echo "orca-accept: fetch wgpu with scripts/fetch-wgpu.sh linux-$arch" >&2; exit 2; }
    base_dir="$work/base"
    local base_src="$work/base-src"
    mkdir -p "$base_dir" "$base_src"
    git archive "$base_ref" | tar -x -C "$base_src"
    (cd "$base_src" && CGO_ENABLED=0 go build -buildvcs=false -o "$base_dir/gallery" ./examples/gallery)
    cp "$wgpu" "$base_dir/libwgpu_native.so"
  fi
}

build_if_needed

for required in "$cand_dir/gallery" "$cand_dir/ambi-agent" "$cand_dir/libwgpu_native.so" "$cand_dir/libaccesskit.so" "$base_dir/gallery" "$base_dir/libwgpu_native.so"; do
  [[ -r $required ]] || { echo "orca-accept: missing required artifact $required" >&2; exit 2; }
done

round_timeout=${ORCA_ACCEPT_ROUND_TIMEOUT:-600s}
for ((r = 1; r <= rounds; r++)); do
  round_dir="$report_dir/round-$r"
  mkdir -p "$round_dir"
  echo "=== orca-accept: session=$session round=$r/$rounds ==="
  timeout --kill-after=10s "$round_timeout" dbus-run-session -- \
    /usr/bin/python3 -EuB "$repo_root/scripts/linux/orca-accept.py" \
      --session "$session" \
      --cand-dir "$cand_dir" \
      --base-dir "$base_dir" \
      --report-dir "$round_dir" \
      ${AMBI_TEST_KEEP_GOING:+--keep-going}
done

echo "orca-accept: all $rounds round(s) passed (reports in $report_dir)"
