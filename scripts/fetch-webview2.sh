#!/bin/sh
# Download and verify the pinned Microsoft.Web.WebView2 NuGet package via
# cmd/ambi-dependencies.
#
# Usage: scripts/fetch-webview2.sh [windows-amd64]
set -eu

if [ "$#" -gt 1 ] || { [ "$#" -eq 1 ] && [ "$1" != "windows-amd64" ]; }; then
	echo "usage: scripts/fetch-webview2.sh [windows-amd64]" >&2
	exit 2
fi

root=$(CDPATH= cd -- "$(dirname -- "$0")/.." && pwd)
cd "$root"

exec go run ./cmd/ambi-dependencies install -target windows-amd64 -components webview2 -dir "$root"
