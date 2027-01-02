package core

import "sync/atomic"

// nextPresentationSubmitSeq allocates process-global non-zero presentation
// submission IDs shared across all windows so presentation feedback never
// collides across windows or restarts.
var nextPresentationSubmitSeq atomic.Uint64

func nextPresentationSubmitID() uint64 {
	for {
		cur := nextPresentationSubmitSeq.Load()
		next := cur + 1
		if next == 0 {
			next = 1
		}
		if nextPresentationSubmitSeq.CompareAndSwap(cur, next) {
			return next
		}
	}
}
