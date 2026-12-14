//go:build race

package ui

import "time"

// Race instrumentation slows large headless trees (such as 30,000-row
// boundary tests on 4-core CI runners) by ~10x, so give Settle a matching
// deadline without relaxing non-race builds.
const headlessTimeout = 60 * time.Second
