#!/usr/bin/env bash
# Build a trimmed, relocatable WPE WebKit 2.54.3+ runtime on an Ubuntu 24.04
# (glibc 2.39) baseline for optional bundling via `ambi-bundle -wpe <out>`
# (ADR-090 §4.5 Track 2).
#
# Output layout:
#   <out>/lib/libWPEWebKit-2.0.so.1 (+ SONAME symlinks and private libs)
#   <out>/libexec/wpe-webkit-2.0/WPEWebProcess
#   <out>/libexec/wpe-webkit-2.0/WPENetworkProcess
#   <out>/COPYING.LIB
#   <out>/PATCHES.md
#
# Usage:
#   scripts/linux/build-wpe-runtime.sh <wpewebkit-source-dir> <output-dir>
#
# Non-interactive, unattended (D2089). Install build prerequisites on Ubuntu
# 24.04 first (cmake, ninja-build, g++, python3, perl, ruby, gperf, bison,
# flex, libglib2.0-dev, libsoup-3.0-dev, libgcrypt20-dev, libtasn1-6-dev,
# libharfbuzz-dev, libicu-dev, libjpeg-dev, libpng-dev, libwebp-dev,
# libxml2-dev, libxslt1-dev, libsqlite3-dev, libatk-bridge2.0-dev,
# libepoxy-dev, libdrm-dev, libxkbcommon-dev, libwayland-dev, libunistring-dev).
set -euo pipefail

if [[ $# -ne 2 ]]; then
  echo "usage: $0 <wpewebkit-source-dir> <output-dir>" >&2
  exit 2
fi

src=$(realpath "$1")
out=$(mkdir -p "$2" && realpath "$2")
build=$(mktemp -d "${TMPDIR:-/tmp}/ambi-wpe-build.XXXXXX")
trap 'rm -rf "$build"' EXIT

# Copy source into build workspace so we can apply the minimal relocation patch
# without dirtying the caller's source checkout.
src_work="$build/src"
cp -a "$src" "$src_work"

# Non-Developer WPE builds compile PKGLIBEXECDIR into .rodata and ignore
# WEBKIT_EXEC_PATH. Enable WEBKIT_EXEC_PATH lookup in ProcessLauncher /
# executablePathOfWebProcess so bundled apps in /opt/<pkg> or portable tarballs
# resolve ../libexec/wpe-webkit-2.0 without rebuilding per install prefix.
patch_note="$out/PATCHES.md"
python3 - "$src_work" "$patch_note" "$(basename "$src")" <<'PY'
import pathlib, sys

root = pathlib.Path(sys.argv[1])
note = pathlib.Path(sys.argv[2])
source_name = sys.argv[3]
target = root / "Source/WebKit/UIProcess/Launcher/glib/ProcessLauncherGLib.cpp"
applied = False
if target.exists():
    text = target.read_text(encoding="utf-8")
    marker = "#if ENABLE(DEVELOPER_MODE)\n    if (const char* execDirectory = g_getenv(\"WEBKIT_EXEC_PATH\"))"
    if marker in text:
        patched = text.replace(
            "#if ENABLE(DEVELOPER_MODE)\n    if (const char* execDirectory = g_getenv(\"WEBKIT_EXEC_PATH\"))",
            "#if 1 /* ambi relocatable bundle: honor WEBKIT_EXEC_PATH in Release builds */\n    if (const char* execDirectory = g_getenv(\"WEBKIT_EXEC_PATH\"))",
            1,
        )
        target.write_text(patched, encoding="utf-8")
        applied = True

if not applied:
    print(f"build-wpe-runtime: WEBKIT_EXEC_PATH relocation patch not applied (missing marker in {target})", file=sys.stderr)
    sys.exit(1)

note.write_text(
    "# WPE WebKit Relocatable Runtime Patches (LGPL-2.1 Disclosure)\n\n"
    f"- Source: `{source_name}`\n"
    f"- `WEBKIT_EXEC_PATH` release-build relocation patch applied: `{applied}`\n"
    "- File: `Source/WebKit/UIProcess/Launcher/glib/ProcessLauncherGLib.cpp`\n"
    "- Purpose: allow `ambi` bundled packages (`.tar.gz` and `/opt/<pkg>` `.deb`)\n"
    "  to locate `../libexec/wpe-webkit-2.0/{WPEWebProcess,WPENetworkProcess}` via\n"
    "  `WEBKIT_EXEC_PATH` while keeping `libWPEWebKit-2.0.so.1` dynamically loaded\n"
    "  (`dlopen`) and end-user replaceable per LGPL-2.1 section 6.\n",
    encoding="utf-8",
)
PY

cmake -S "$src_work" -B "$build/obj" -G Ninja \
  -DPORT=WPE \
  -DCMAKE_BUILD_TYPE=Release \
  -DCMAKE_INSTALL_PREFIX="$build/stage" \
  -DCMAKE_INSTALL_LIBDIR=lib \
  -DCMAKE_INSTALL_LIBEXECDIR=libexec \
  -DENABLE_WPE_PLATFORM=ON \
  -DENABLE_WPE_PLATFORM_HEADLESS=ON \
  -DENABLE_WPE_1_1_API=OFF \
  -DENABLE_MINIBROWSER=OFF \
  -DENABLE_INTROSPECTION=OFF \
  -DENABLE_DOCUMENTATION=OFF \
  -DENABLE_BUBBLEWRAP_SANDBOX=OFF \
  -DENABLE_VIDEO=OFF \
  -DENABLE_WEB_AUDIO=OFF \
  -DENABLE_GAMEPAD=OFF \
  -DENABLE_SPEECH_SYNTHESIS=OFF \
  -DENABLE_JOURNALD_LOG=OFF \
  -DENABLE_WAYLAND_TARGET=OFF \
  -DENABLE_GBM_RENDERER=OFF \
  -DUSE_GSTREAMER_GL=OFF \
  -DUSE_LCMS=OFF \
  -DUSE_AVIF=OFF \
  -DUSE_JPEGXL=OFF

ninja -C "$build/obj" -j "${AMBI_WPE_JOBS:-$(nproc)}"
cmake --install "$build/obj" --strip

mkdir -p "$out/lib" "$out/libexec/wpe-webkit-2.0"
cp -a "$build/stage/lib"/libWPEWebKit-2.0.so* "$out/lib/"
cp -a "$build/stage/libexec/wpe-webkit-2.0/WPEWebProcess" "$out/libexec/wpe-webkit-2.0/"
cp -a "$build/stage/libexec/wpe-webkit-2.0/WPENetworkProcess" "$out/libexec/wpe-webkit-2.0/"

for lic in Source/WebCore/LICENSE-LGPL-2.1 Source/WebKit/LICENSE COPYING.LIB; do
  if [[ -f "$src_work/$lic" ]]; then
    cp "$src_work/$lic" "$out/COPYING.LIB"
    break
  fi
done
if [[ ! -f "$out/COPYING.LIB" ]]; then
  echo "build-wpe-runtime: missing LGPL license file in $src_work" >&2
  exit 1
fi

echo "build-wpe-runtime: staged relocatable WPE runtime in $out"
ls -lh "$out/lib" "$out/libexec/wpe-webkit-2.0"
