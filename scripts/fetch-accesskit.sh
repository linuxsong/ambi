#!/bin/sh
# Download and verify the pinned AccessKit C library via cmd/ambi-dependencies.
#
# Usage: scripts/fetch-accesskit.sh [darwin-arm64|linux-amd64|linux-arm64|windows-amd64|all]...
# Default: the host platform.
set -eu

root=$(CDPATH= cd -- "$(dirname -- "$0")/.." && pwd)
cd "$root"

if [ "$#" -eq 0 ]; then
	exec go run ./cmd/ambi-dependencies install -components accesskit -dir "$root"
fi

for target in "$@"; do
	go run ./cmd/ambi-dependencies install -components accesskit -target "$target" -dir "$root"
done
