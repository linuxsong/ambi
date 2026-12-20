//go:build ambi_metrics && windows

package ui

import "golang.org/x/sys/windows"

func currentOSThreadID() uint64 {
	return uint64(windows.GetCurrentThreadId())
}
