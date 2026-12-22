//go:build ambi_dev || race

package core

import "sync/atomic"

type threadGuard struct {
	ownerGID atomic.Uint64
}

func (a *App) bindUIThread() {
	if a == nil {
		return
	}
	if gid := currentGoroutineID(); gid != 0 {
		a.thread.ownerGID.CompareAndSwap(0, gid)
	}
}

func (a *App) checkUIThread(op string) {
	if a == nil {
		return
	}
	gid := currentGoroutineID()
	owner := a.thread.ownerGID.Load()
	if owner == 0 {
		if a.thread.ownerGID.CompareAndSwap(0, gid) {
			return
		}
		owner = a.thread.ownerGID.Load()
	}
	if gid != owner {
		panic(lifecyclePhaseError{op: op, phase: "non-UI thread"})
	}
}
