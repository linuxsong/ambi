//go:build ambi_metrics && (!(darwin || linux || windows) || ios || android)

package ui

import "time"

func processStartTime() time.Time { return time.Time{} }
