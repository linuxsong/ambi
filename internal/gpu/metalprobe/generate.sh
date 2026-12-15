#!/usr/bin/env bash
# Run from the probe directory. Rust and Naga are maintainer tools only.
set -euo pipefail
cd "$(dirname "$0")/generate"
export CARGO_TARGET_DIR="${CARGO_TARGET_DIR:-../../../../.cache/metal-probe}"
wgsl=$(mktemp)
trap 'rm -f "$wgsl"' EXIT
cargo run --locked --quiet > "$wgsl"
shasum -a 256 "$wgsl" ../ambi.metal | awk '{ print $1 }' > ../shader.sha256
