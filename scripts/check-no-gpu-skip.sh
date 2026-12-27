#!/usr/bin/env bash
# Verify that a `go test -v` log contains no test skip or fallback log caused
# by a missing GPU adapter, native wgpu-native library, Metal/Vulkan device,
# or surface texture.
#
# Anchoring on `testing` file:line output ignores intentional stderr lines
# emitted by negative-path unit tests such as
# TestGPUStartupFailureAllStagesAndDialogPolicy.
set -euo pipefail

if [[ $# -ne 1 || -z ${1:-} ]]; then
  echo "usage: check-no-gpu-skip.sh <go-test-v-log>" >&2
  exit 2
fi
log=$1
if [[ ! -f $log || ! -r $log ]]; then
  echo "check-no-gpu-skip: unreadable log: $log" >&2
  exit 2
fi

pattern='^[[:space:]]+[^[:space:]]+_test\.go:[0-9]+:.*(gpu unavailable:|no usable GPU adapter|library not found|no GPU renderer|real wgpu-native renderer unavailable|GPU backend unavailable|wgpu-native unavailable|wgpu-native not installed|no GPU adapter|CAMetalLayer unavailable|QuartzCore:|no surface texture acquired|Metal framework unavailable|no Metal GPU device available|failed to create Metal command queue|no Vulkan adapter|D3D11 unavailable:|no D3D11 adapter)'
rc=0
grep -E -- "$pattern" "$log" || rc=$?
if (( rc == 0 )); then
  echo "check-no-gpu-skip: GPU tests were skipped or fell back due to missing adapter, library, or surface" >&2
  exit 1
elif (( rc == 1 )); then
  exit 0
else
  echo "check-no-gpu-skip: grep failed with status $rc on $log" >&2
  exit 2
fi
