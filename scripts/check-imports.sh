#!/usr/bin/env bash
# Enforces the dependency direction from docs/ARCHITECTURE.md §2 and ADR-128 §3.
set -euo pipefail
cd "$(dirname "$0")/.."
# shellcheck source=scripts/lib/cached-go-tool.sh
source scripts/lib/cached-go-tool.sh
ambi_run_cached_go_tool ./internal/cmd/importcheck
