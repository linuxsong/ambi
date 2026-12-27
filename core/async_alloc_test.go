//go:build !ambi_dev && !race

package core

import "testing"

func TestHandleUpdateAndResourceGetZeroAllocs(t *testing.T) {
	noopFn := func(*Cx) {}

	// 1. Inert Handle.Update (non-capturing or reused fn): 0 allocs/op.
	inertH := &Handle{}
	if allocs := testing.AllocsPerRun(100, func() {
		_ = inertH.Update(func(*Cx) {})
	}); allocs != 0 {
		t.Fatalf("inert Handle.Update allocs = %v, want 0", allocs)
	}

	// 2. Dead component Handle.Update (reused fn): 0 allocs/op.
	show := NewState(true)
	var deadH *Handle
	hc := newAsyncTestHeadless(t, Func(func(cx *Cx) Element {
		if show.Get(cx) {
			return Mount(func(*InitContext) *mountHookComp {
				return &mountHookComp{onMount: func(mcx *Cx) { deadH = mcx.Handle() }}
			})
		}
		return Div()
	}), nil)
	show.Set(false)
	hc.Frame()
	if deadH == nil {
		t.Fatal("expected deadH")
	}
	if allocs := testing.AllocsPerRun(100, func() {
		_ = deadH.Update(noopFn)
	}); allocs != 0 {
		t.Fatalf("dead Handle.Update allocs = %v, want 0", allocs)
	}

	// 3. Closed window Handle.Update (reused fn): 0 allocs/op.
	hcClosed := newAsyncTestHeadless(t, Div(), nil)
	var closedH *Handle
	hcClosed.win.Run(func(cx *Cx) { closedH = cx.Handle() })
	hcClosed.Close()
	if allocs := testing.AllocsPerRun(100, func() {
		_ = closedH.Update(noopFn)
	}); allocs != 0 {
		t.Fatalf("closed Handle.Update allocs = %v, want 0", allocs)
	}

	// 4. Active steady-state Handle.Update (reused fn, pre-sized extPosts.queue): 0 allocs/op.
	var liveH *Handle
	hc.win.Run(func(cx *Cx) { liveH = cx.Handle() })
	hc.app.postMu.Lock()
	hc.app.extPosts.queue = make([]extPostItem, 0, 128)
	hc.app.postMu.Unlock()
	if allocs := testing.AllocsPerRun(100, func() {
		_ = liveH.Update(noopFn)
		hc.app.postMu.Lock()
		hc.app.extPosts.queue = hc.app.extPosts.queue[:0]
		hc.app.postMu.Unlock()
	}); allocs != 0 {
		t.Fatalf("active steady-state Handle.Update allocs = %v, want 0", allocs)
	}

	// 5. Resource.Get(cx) steady-state read: 0 allocs/op.
	el, resPtr := mountResHost[int, int](
		func(ic *InitContext) *Resource[int] {
			return NewResource(
				ic,
				func(ReadContext) (int, bool) { return 0, false },
				func(ResourceContext, int) (int, error) { return 1, nil },
			)
		},
		nil, nil, nil, true,
	)
	hcRes := newAsyncTestHeadless(t, el, nil)
	res := *resPtr
	var winCx *Cx
	hcRes.win.Run(func(cx *Cx) { winCx = cx })
	if allocs := testing.AllocsPerRun(100, func() {
		_ = res.Get(winCx)
	}); allocs != 0 {
		t.Fatalf("Resource.Get(cx) allocs = %v, want 0", allocs)
	}

	// 6. Purely synchronous Settle() allocates zero time.Timer instances and zero steady-state allocs.
	hcSync := newAsyncTestHeadless(t, Div(), nil)
	hcSync.Settle()
	if hcSync.settleTimer != nil {
		t.Fatal("purely synchronous Settle must not allocate settleTimer")
	}
	if allocs := testing.AllocsPerRun(50, func() {
		hcSync.Settle()
	}); allocs != 0 {
		t.Fatalf("purely synchronous Settle allocs = %v, want 0", allocs)
	}
	if hcSync.settleTimer != nil {
		t.Fatal("settleTimer must remain nil after repeated synchronous Settle")
	}
}
