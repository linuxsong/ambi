#!/usr/bin/env bash
# Enforces the dependency direction from docs/ARCHITECTURE.md §2 and ADR-128 §3.
set -euo pipefail
cd "$(dirname "$0")/.."
exec go run ./internal/cmd/importcheck
