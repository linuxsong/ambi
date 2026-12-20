//go:build ambi_metrics && !((darwin && !ios) || (linux && !android) || windows)

package ui

func currentOSThreadID() uint64 {
	return 0
}
