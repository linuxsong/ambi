//go:build !race

package core

import (
	"testing"
	"unsafe"

	"github.com/linuxsong/ambi/internal/corebridge"
)

func TestFocusRingActiveDescendantFrameStateSizes(t *testing.T) {
	if got := unsafe.Sizeof(paintedFocusRingTarget{}); got != 16 {
		t.Fatalf("sizeof(paintedFocusRingTarget)=%d, want 16", got)
	}
	if got := unsafe.Sizeof(frameFocusRing{}); got != 24 {
		t.Fatalf("sizeof(frameFocusRing)=%d, want 24 for a 16-byte target plus handoff and alignment", got)
	}
}

func newActiveDescendantAllocFixture(tb testing.TB) (*headlessCore, paintedFocusRingTarget) {
	tb.Helper()
	hostRef, rowRef := NewRef(), NewRef()
	root := WithSemantics(
		NewSemantics().Role(RoleListBox).ActiveDescendant(rowRef).Build(),
		Div().Ref(hostRef).Focusable(true).Style(
			NewStyle().Width(140).Height(70).FocusRing(FocusRingActiveDescendant).Build(),
		).Child(Div().Ref(rowRef).Style(NewStyle().Width(100).Height(30).Build())),
	)
	hc := newHeadlessCore(corebridge.HeadlessConfig{
		Root:                 root,
		Width:                400,
		Height:               400,
		Scale:                1,
		ManualClock:          true,
		VerifyIncremental:    true,
		VerifyIncrementalSet: true,
	})
	tb.Cleanup(hc.Close)
	sendKeyAndSettle(hc, KeyEvent{Key: KeyTab})
	return hc, focusRingTargetForTest(hc.win.pipeline.tree.arena.resolve(rowRef.NodeID()), false)
}

func TestFocusRingActiveDescendantPredictionAndResolveZeroAllocs(t *testing.T) {
	hc, wantTarget := newActiveDescendantAllocFixture(t)
	p := hc.win.pipeline
	root := p.tree.rootNode()
	wantFocus := p.focusNodeID()
	for range 3 {
		p.predictSettledFocusState(root)
		p.resolveFrameFocusRing(root)
	}
	predictAllocs := testing.AllocsPerRun(1000, func() {
		focus, visible := p.predictSettledFocusState(root)
		if focus != wantFocus || !visible {
			t.Fatalf("predicted focus=(%v,%v), want (%v,true)", focus, visible, wantFocus)
		}
	})
	if predictAllocs != 0 {
		t.Fatalf("predictSettledFocusState allocated %v allocs/op, want 0", predictAllocs)
	}
	resolveAllocs := testing.AllocsPerRun(1000, func() {
		got := p.resolveFrameFocusRing(root)
		if got.target != wantTarget || got.handoff {
			t.Fatalf("resolved focus ring=%+v, want target=%+v without handoff", got, wantTarget)
		}
	})
	if resolveAllocs != 0 {
		t.Fatalf("resolveFrameFocusRing allocated %v allocs/op, want 0", resolveAllocs)
	}
}

func BenchmarkFocusRingActiveDescendantResolve(b *testing.B) {
	hc, wantTarget := newActiveDescendantAllocFixture(b)
	p := hc.win.pipeline
	root := p.tree.rootNode()
	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		if got := p.resolveFrameFocusRing(root); got.target != wantTarget {
			b.Fatalf("resolved target=%+v, want %+v", got.target, wantTarget)
		}
	}
}
