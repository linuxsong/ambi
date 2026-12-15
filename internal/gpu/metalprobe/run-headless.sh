#!/usr/bin/env bash
# Explicitly headless, even when invoked from a window-enabled shell.
set -euo pipefail
cd "$(dirname "$0")/../../.."
unset AMBI_METAL_WINDOW AMBI_METAL_VIRTUAL_DISPLAY AMBI_PROBE_CHILD
export CGO_ENABLED=0
export AMBI_PROBE_PROFILE="${1:-full}"
case "$(go env GOOS)/$(go env GOARCH)/$AMBI_PROBE_PROFILE" in
  darwin/arm64/full|darwin/arm64/smoke|linux/*/smoke) ;;
  *) echo "Use full or smoke on Apple silicon, or smoke on Linux (wgpu only)." >&2; exit 2 ;;
esac
export AMBI_PROBE_REPORT="${2:-$(mktemp -d)/headless.json}"
if [[ "$AMBI_PROBE_REPORT" != /* || -e "$AMBI_PROBE_REPORT" || -L "$AMBI_PROBE_REPORT" ]]; then
  echo "Choose an unused absolute output path." >&2
  exit 2
fi
echo "Headless report: $AMBI_PROBE_REPORT"
package=./internal/gpu/metalprobe
tags=ambimetalbench,ambimetalcompare
# Do not start the timing workers unless the pixel and lifetime gates pass.
AMBI_PROBE_REPORT= go test -count=1 -timeout=120s -v -tags "$tags" "$package"
go test -count=1 -timeout=30m -v -tags "$tags" -run '^TestHeadlessSuite$' "$package"
test -s "$AMBI_PROBE_REPORT"
