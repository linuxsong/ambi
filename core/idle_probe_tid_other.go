//go:build ambi_metrics && !(darwin && !ios && arm64) && !(linux && !android) && !windows

package core

func currentOSThreadID() uint64 {
	return 0
}
