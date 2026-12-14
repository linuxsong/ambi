#!/usr/bin/env bash
# Opt-in real Fcitx5 Pinyin, using sway and input-method-v2.
# Install fcitx5, fcitx5-chinese-addons, wtype and the sway CI dependencies.
set -euo pipefail
cd "$(dirname "$0")/../.."
export AMBI_WAYLAND_REAL_IME=1 AMBI_WAYLAND_IME_TRACE=1 AMBI_GPU_ERROR_DIALOG="${AMBI_GPU_ERROR_DIALOG:-0}"
exec scripts/linux/wayland-sway-test.sh
