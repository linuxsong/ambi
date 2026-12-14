//go:build !race

package ui

import "time"

const headlessTimeout = 10 * time.Second
