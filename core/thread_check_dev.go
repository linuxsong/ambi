//go:build ambi_dev || race

package core

import "runtime"

type threadGuard struct {
	ownerGID uint64
}

func currentGoroutineID() uint64 {
	var buf [64]byte
	n := runtime.Stack(buf[:], false)
	const prefix = "goroutine "
	if n <= len(prefix) {
		return 0
	}
	var id uint64
	for i := len(prefix); i < n; i++ {
		c := buf[i]
		if c == ' ' {
			return id
		}
		if c < '0' || c > '9' {
			return 0
		}
		id = id*10 + uint64(c-'0')
	}
	return id
}

func (a *App) bindUIThread() {
	if a == nil || a.thread.ownerGID != 0 {
		return
	}
	a.thread.ownerGID = currentGoroutineID()
}

func (a *App) checkUIThread(op string) {
	if a == nil {
		return
	}
	gid := currentGoroutineID()
	if a.thread.ownerGID == 0 {
		a.thread.ownerGID = gid
		return
	}
	if gid != a.thread.ownerGID {
		panic(lifecyclePhaseError{op: op, phase: "non-UI thread"})
	}
}
