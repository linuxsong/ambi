#!/usr/bin/env bash
# ADR-009 §2.9 benchmark comparison (D2082, D2094, D2095).
#   scripts/bench-ab.sh BASE [GROUP...]
# Thin wrapper around `internal/cmd/ambi-test` (`scripts/test.sh bench`).
# Compares the current working tree (the candidate) with revision BASE in
# alternating rounds (rule 1), splits allocation (rules 6-7) from timing
# (rules 3, 4, 8, 9), and gates timing on host, power, load and CI noise.
# Non-judging hosts and allocation-only runs still judge allocs/op and B/op
# (default 5 rounds, without claiming bench.lock or waiting for quiet load).
# Groups, thresholds and judging hosts live in internal/cmd/ambi-test
# (scripts/test.sh -h, scripts/test.sh list -json).
# Exit 0: allocation and timing both passed. 1: timing regression or error.
# 2: items to explain or timing unjudged (non-judging host/battery/low-power/
# load/noise/other benchmarks).
set -euo pipefail
cd "$(dirname "$0")/.."
exec scripts/test.sh bench "$@"
