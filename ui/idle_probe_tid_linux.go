//go:build ambi_metrics && linux && !android

package ui

import "syscall"

func currentOSThreadID() uint64 {
	tid := syscall.Gettid()
	if tid <= 0 {
		return 0
	}
	return uint64(tid)
}
