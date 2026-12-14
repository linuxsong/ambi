//go:build darwin && !ios && arm64

package darwin

import "testing"

func TestNestedPostWake(t *testing.T) {
	a := &app{}
	// Model a coalescing source. The first perform has already consumed it.
	signaled := false
	wake := func() { signaled = true }
	var order string
	a.Post(func() {
		order += "A"
		a.Post(func() { order += "C" })
		if !signaled {
			t.Fatal("nested tracking loop would sleep with two callbacks queued")
		}
		signaled = false
		a.drainPostedBatch(wake)
		order += "D"
	})
	a.Post(func() { order += "B" })
	a.drainPostedBatch(wake)
	if order != "ABCD" || len(a.queue) != 0 {
		t.Fatalf("nested order = %q, pending = %d", order, len(a.queue))
	}
}

func TestPostWakeAfterNestedBudget(t *testing.T) {
	a := &app{}
	signaled := false
	wake := func() { signaled = true }
	var calls int
	a.Post(func() {
		a.Post(func() {
			a.Post(func() { calls++ })
		})
		a.drainPostedBatch(wake)
		if calls != 0 || !signaled {
			t.Fatal("nested drain did not defer and signal the repost")
		}
		signaled = false // the outer loop must recheck on return
	})
	a.drainPostedBatch(wake)
	if calls != 0 || !signaled {
		t.Fatal("outer drain lost the pending wake or exceeded its budget")
	}
	signaled = false
	a.drainPostedBatch(wake)
	if calls != 1 || signaled {
		t.Fatalf("repost calls = %d, idle wake = %v", calls, signaled)
	}
}
