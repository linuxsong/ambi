#!/usr/bin/env bash
# Run only the WPE preflight, with a fake dynamic loader and no display.
set -euo pipefail
cd "$(dirname "$0")/../.."
work=$(mktemp -d "${TMPDIR:-/tmp}/ambi-preflight.XXXXXX")
trap 'rm -rf "$work"' EXIT
for bin in weston Xvfb xdpyinfo dbus-run-session timeout; do
  ln -s /usr/bin/false "$work/$bin"
done
# Stop at the first post-preflight command, before enabling GUI tests.
cat >"$work/go" <<'GO'
#!/bin/sh
[ "$1 $2" = "env GOARCH" ] || exit 99
exit 70
GO
chmod +x "$work/go"
cat >"$work/ctypes.py" <<'PY'
import os

class CDLL:
    def __init__(self, name):
        with open(os.environ["OPENED"], "a") as log:
            print(name, file=log)
        if os.environ["FOUND"] not in (name, "*"):
            raise OSError(name)
        major, minor, micro = map(int, os.environ["VERSION"].split("."))
        if os.environ["MISSING"] != "display":
            self.wpe_display_get_default = lambda: 1
        self.webkit_get_major_version = lambda: major
        self.webkit_get_minor_version = lambda: minor
        if os.environ["MISSING"] != "version":
            self.webkit_get_micro_version = lambda: micro
PY
export PATH="$work:$PATH" PYTHONPATH="$work" OPENED="$work/opened"
check() {
  local rc=0
  : >"$OPENED"
  AMBI_WPE_LIB="$1" FOUND="$2" VERSION="$3" MISSING="$4" \
    "$BASH" scripts/linux/wpe-e2e-test.sh >"$work/out" 2>&1 || rc=$?
  if [[ $rc != "$5" || $(paste -sd, "$OPENED") != "$6" ]]; then
    echo "preflight $* returned $rc and opened:" >&2
    cat "$OPENED" "$work/out" >&2
    exit 1
  fi
  if [[ $rc == 2 ]]; then grep -q 'wpe-e2e-test:' "$work/out"; fi
}

a=libWPEWebKit-2.0.so.1
b=libWPEWebKit-2.0.so
check '' '*' 2.54.3 '' 70 "$a"
check '' "$b" 2.55.0 '' 70 "$a,$b"
check '' none 2.54.3 '' 2 "$a,$b"
check '/my lib/wpe.so' '/my lib/wpe.so' 2.54.3 '' 70 '/my lib/wpe.so'
check './relative/wpe.so' '*' 2.54.4 '' 70 "$PWD/./relative/wpe.so"
check '/missing' "$a" 2.55.0 '' 2 '/missing'
check '' '*' 2.54.2 '' 2 "$a"
check '' '*' 3.0.0 '' 2 "$a"
check '' '*' 2.53.99 '' 2 "$a"
check '' '*' 2.54.3 display 2 "$a"
check '' '*' 2.54.3 version 2 "$a"
echo "WPE preflight tests: ok"
