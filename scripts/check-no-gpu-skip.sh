#!/usr/bin/env bash
# Verify that a `go test -v` log contains no test skip or fallback log caused
# by a missing GPU adapter or native wgpu-native library.
#
# Anchoring on `testing` file:line output ignores intentional stderr lines
# emitted by negative-path unit tests such as
# TestGPUStartupFailureAllStagesAndDialogPolicy.
set -euo pipefail

log=${1:?usage: check-no-gpu-skip.sh <go-test-v-log>}
if grep -E '^[[:space:]]+[^[:space:]]+_test\.go:[0-9]+:.*(no usable GPU adapter|library not found|no GPU renderer|real wgpu-native renderer unavailable|GPU backend unavailable on this target)' "$log"; then
  echo "check-no-gpu-skip: GPU tests were skipped or fell back due to missing adapter or library" >&2
  exit 1
fi
