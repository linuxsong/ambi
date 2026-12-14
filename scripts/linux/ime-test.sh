#!/usr/bin/env bash
# Run the real input method tests (e2e/ime) against fcitx5 and/or IBus with
# Chinese pinyin, in a private Xorg (scripts/linux/x11-test.sh) and a private
# D-Bus session. Linux with the packages of scripts/linux/ime.Dockerfile.
#
#   scripts/linux/ime-test.sh [fcitx5|ibus|all] [go test flags...]   default: all
#
# Run from macOS or Linux inside the unified Ubuntu 26.10 container stack:
#   scripts/linux/container-test.sh ime
#
# Or build the thin IME layer manually over gui.Dockerfile and invoke with --rm:
#   docker build --platform linux/arm64 -t ambi-gui-linux-arm64:dev - <scripts/linux/gui.Dockerfile
#   docker build --platform linux/arm64 --build-arg BASE=ambi-gui-linux-arm64:dev \
#     -t ambi-ime-linux-arm64:dev -f scripts/linux/ime.Dockerfile scripts/linux
#   docker run --rm --platform linux/arm64 -v "$PWD:/src:ro" ambi-ime-linux-arm64:dev \
#     bash scripts/linux/ime-test.sh all
set -euo pipefail
export AMBI_GPU_ERROR_DIALOG="${AMBI_GPU_ERROR_DIALOG:-0}"
cd "$(dirname "$0")/../.."
which=${1:-all}
[[ $# -gt 0 ]] && shift
case $which in
  all) ims=(fcitx5 ibus) ;;
  fcitx5 | ibus) ims=("$which") ;;
  *) echo "ime-test: want fcitx5, ibus or all, got $which" >&2; exit 2 ;;
esac
for tool in dbus-run-session "${ims[@]/ibus/ibus-daemon}"; do
  command -v "$tool" >/dev/null || { echo "ime-test: $tool not installed" >&2; exit 2; }
done
[[ $# -gt 0 ]] || set -- -v
export AMBI_X11_PKGS=./e2e/ime/
export AMBI_WGPU_LIB=${AMBI_WGPU_LIB:-${WGPU_NATIVE_LIB:-}}
status=0
work_log=$(mktemp -d "${TMPDIR:-/tmp}/ambi-ime.XXXXXX")
trap 'rm -rf "$work_log"' EXIT
for im in "${ims[@]}"; do
  echo "== ime-test: $im"
  log_file="$work_log/$im.log"
  if ! AMBI_IME_TESTS=$im dbus-run-session -- scripts/linux/x11-test.sh -timeout 20m -run '^TestInputMethod$' "$@" 2>&1 | tee "$log_file"; then
    status=1
  elif grep -qE '^--- SKIP|^    --- SKIP|warning: no tests to run|\[no tests to run\]' "$log_file"; then
    echo "ime-test: $im skipped required TestInputMethod" >&2
    status=1
  fi
done
exit $status
