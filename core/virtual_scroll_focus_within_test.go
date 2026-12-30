package core

import (
	"errors"
	"strconv"
	"testing"

	"github.com/linuxsong/ambi/internal/corebridge"
)

func focusWithinBox(ref *Ref, child Element) Element {
	return Div().Ref(ref).
		Style(NewStyle().Width(140).Height(100).Background(ColorSurface).
			FocusRing(FocusRingWithin).
			FocusWithin(NewStyle().Background(RGB(0x2277bb)).Build()).Build()).
		Children(child)
}

func requireFocusWithinCleared(t *testing.T, hc *headlessCore, outer *RenderNode) {
	t.Helper()
	tree, th := hc.liveTree(), hc.app.Theme()
	if outer.flags&flagHasFocusWithin != 0 || len(tree.focusWithinChain) != 0 {
		t.Fatalf("stale focus-within: chain=%v flags=%#x", tree.focusWithinChain, outer.flags)
	}
	if rs, ok := outer.effectiveResolvedStyle(); !ok || rs.bg != ColorSurface.Resolve(th) {
		t.Fatalf("published frame kept the focus-within background: %+v", rs.bg)
	}
	if hasOuterFocusRingQuad(hc.win.pipeline.render.presentedScene(), outer.bounds, th.Focus, th) {
		t.Fatal("published frame kept the focus-within ring")
	}
	requireOracleClean(t, hc)
}

func requireOracleClean(t *testing.T, hc *headlessCore) {
	t.Helper()
	if err := hc.win.pipeline.lastVerifyErr; err != nil {
		t.Fatalf("frame oracle: %v", err)
	}
	hc.Settle()
	if err := hc.VerifyIncremental(); err != nil {
		t.Fatalf("VerifyIncremental: %v", err)
	}
}

func TestVirtualScrollFocusedRowUnmountClearsFocusWithinInSameFrame(t *testing.T) {
	for _, tc := range []struct {
		name      string
		inOverlay bool
		shrink    bool
	}{
		{name: "main_scroll_away"},
		{name: "main_items_removed", shrink: true},
		{name: "overlay_scroll_away", inOverlay: true},
		{name: "overlay_items_removed", inOverlay: true, shrink: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctrl := NewScrollController()
			count := NewState(40)
			outerRef, itemRef := NewRef(), NewRef()
			build := func(cx *Cx) Element {
				return focusWithinBox(outerRef, VirtualScroll(VirtualScrollSpec{
					Axis:       ScrollAxisVertical,
					Controller: ctrl,
					ItemCount:  count.Get(cx),
					ItemExtent: 20,
					BuildItem: func(_ *VirtualScrollContext, idx int) Element {
						if idx != 2 {
							return Div()
						}
						return Div().Ref(itemRef).Focusable(true).
							Style(NewStyle().FocusRing(FocusRingNone).Build())
					},
				}).Style(vsBoxStyle(120, 60)))
			}
			root := Func(build)
			if tc.inOverlay {
				pos := Point{X: 10, Y: 10}
				root = Func(func(*Cx) Element {
					return Overlay(OverlaySpec{Position: &pos, Content: build})
				})
			}
			hc := newTestHeadless(t, corebridge.HeadlessConfig{
				Root: root, Width: 240, Height: 160,
				VerifyIncremental: true, VerifyIncrementalSet: true,
			})
			defer hc.Close()
			hc.Frame()
			hc.Focus(uint64(itemRef.NodeID()))
			hc.Settle()
			outer := hc.liveTree().arena.resolve(outerRef.NodeID())
			if outer.flags&flagHasFocusWithin == 0 {
				t.Fatal("expected focus-within through the VirtualScroll row")
			}

			if tc.shrink {
				count.Set(1)
			} else {
				ctrl.ScrollTo(hc.liveTree().baseCx(), Point{Y: 400}, ScrollOptions{})
			}
			hc.Frame()
			if itemRef.NodeID().Valid() {
				t.Fatal("expected the focused row to unmount")
			}
			requireFocusWithinCleared(t, hc, outer)
		})
	}
}

func TestVirtualScrollRowReparentMovesFocusWithinInSameFrame(t *testing.T) {
	moved := NewState(false)
	key := NewGlobalKey()
	itemRef := NewRef()
	parentRefs := [2]*Ref{NewRef(), NewRef()}
	within := RGB(0x2277bb)
	hc := newTestHeadless(t, corebridge.HeadlessConfig{
		Root: VirtualScroll(VirtualScrollSpec{
			Axis:       ScrollAxisVertical,
			ItemCount:  1,
			ItemExtent: 40,
			BuildItem: func(vc *VirtualScrollContext, _ int) Element {
				owner := 0
				if moved.Get(vc) {
					owner = 1
				}
				parents := make([]Element, len(parentRefs))
				for i, ref := range parentRefs {
					parent := Div().Ref(ref).Style(NewStyle().Width(50).Height(30).Background(ColorSurface).
						FocusWithin(NewStyle().Background(within).Build()).Build())
					if i == owner {
						parent = parent.Children(Div().GlobalKey(key).Ref(itemRef).Focusable(true).Style(vsBoxStyle(20, 20)))
					}
					parents[i] = parent
				}
				return Row(parents...)
			},
		}).Style(vsBoxStyle(120, 60)),
		Width: 140, Height: 80,
		VerifyIncremental: true, VerifyIncrementalSet: true,
	})
	defer hc.Close()
	hc.Frame()
	hc.Focus(uint64(itemRef.NodeID()))
	hc.Settle()
	focused := itemRef.NodeID()

	moved.Set(true)
	hc.Frame()
	if itemRef.NodeID() != focused || hc.win.focus.nodeID != focused {
		t.Fatalf("reparent lost identity: item=%d focus=%d want=%d", itemRef.NodeID(), hc.win.focus.nodeID, focused)
	}
	th := hc.app.Theme()
	for i, want := range [2]Color{ColorSurface, within} {
		parent := hc.liveTree().arena.resolve(parentRefs[i].NodeID())
		if rs, ok := parent.effectiveResolvedStyle(); !ok || rs.bg != want.Resolve(th) {
			t.Fatalf("parent %d published background %+v, want %+v", i, rs.bg, want.Resolve(th))
		}
	}
	requireOracleClean(t, hc)
}

func TestVirtualScrollRowPaintFallbackClearsFocusWithinInSameFrame(t *testing.T) {
	boom := NewState(false)
	outerRef, itemRef, canvasRef, fallbackRef := NewRef(), NewRef(), NewRef(), NewRef()
	hc := newTestHeadless(t, corebridge.HeadlessConfig{
		Root: Func(func(*Cx) Element {
			return focusWithinBox(outerRef, VirtualScroll(VirtualScrollSpec{
				Axis:       ScrollAxisVertical,
				ItemCount:  3,
				ItemExtent: 20,
				BuildItem: func(_ *VirtualScrollContext, idx int) Element {
					if idx != 1 {
						return Div()
					}
					return ErrorBoundary(func(*Cx) Element {
						return Div().Ref(itemRef).Focusable(true).
							Style(NewStyle().FocusRing(FocusRingNone).Build()).
							Children(Canvas(func(*Painter) {
								if boom.Peek() {
									panic(errors.New("row-paint-boom"))
								}
							}).Ref(canvasRef).Style(vsBoxStyle(10, 10)))
					}, func(error, func()) Element { return Div().Ref(fallbackRef) })
				},
			}).Style(vsBoxStyle(120, 60)))
		}),
		Width: 240, Height: 160,
		VerifyIncremental: true, VerifyIncrementalSet: true,
	})
	defer hc.Close()
	hc.Frame()
	hc.Focus(uint64(itemRef.NodeID()))
	hc.Settle()
	tree := hc.liveTree()
	outer := tree.arena.resolve(outerRef.NodeID())
	if outer.flags&flagHasFocusWithin == 0 {
		t.Fatal("expected focus-within before the paint fault")
	}

	boom.Set(true)
	tree.markDirty(tree.arena.resolve(canvasRef.NodeID()), dirtyPaint)
	hc.Frame()
	if itemRef.NodeID().Valid() || !fallbackRef.NodeID().Valid() {
		t.Fatalf("fallback handles not published: item=%d fallback=%d", itemRef.NodeID(), fallbackRef.NodeID())
	}
	requireFocusWithinCleared(t, hc, outer)
}

func TestVirtualScrollRowUnmountInvalidatesReadOnlySelection(t *testing.T) {
	ctrl := NewScrollController()
	hc := newROSelHC(SelectionScope(VirtualScroll(VirtualScrollSpec{
		Axis:       ScrollAxisVertical,
		Controller: ctrl,
		ItemCount:  40,
		ItemExtent: 20,
		BuildItem: func(_ *VirtualScrollContext, idx int) Element {
			return Text("row " + strconv.Itoa(idx)).ID("sel-row-" + strconv.Itoa(idx))
		},
	}).Style(vsBoxStyle(120, 60))), 140, 80, 1, true)
	defer hc.Close()
	hc.Frame()
	from, to := roLookupNode(t, hc, "sel-row-0").bounds, roCenter(roLookupNode(t, hc, "sel-row-1"))
	roSendMouseDown(hc, Point{X: from.X + 1, Y: from.Y + 5}, 0, 1)
	roSendMouseMove(hc, to, PointerButtonsPrimary)
	roSendMouseUp(hc, to)
	hc.Frame()
	if sel := &hc.win.textSel; !sel.active || sel.anchor.nodeID == sel.focus.nodeID {
		t.Fatalf("expected a selection across two rows: %+v", sel)
	}
	requireOracleClean(t, hc)

	ctrl.ScrollTo(hc.liveTree().baseCx(), Point{Y: 400}, ScrollOptions{})
	hc.Frame()
	if hc.win.textSel.active {
		t.Fatal("selection survived the unmount of both endpoint rows")
	}
	requireOracleClean(t, hc)
}

func TestVirtualScrollRowTracksWindowActive(t *testing.T) {
	builds := 0
	var observed bool
	hc := newTestHeadless(t, corebridge.HeadlessConfig{
		Root: VirtualScroll(VirtualScrollSpec{
			Axis:       ScrollAxisVertical,
			ItemCount:  1,
			ItemExtent: 20,
			BuildItem: func(vc *VirtualScrollContext, _ int) Element {
				active := vc.Cx().WindowActive()
				if !IsVerifyReadOnly(vc) {
					builds++
					observed = active
				}
				return Div().ID("active-" + strconv.FormatBool(active))
			},
		}).Style(vsBoxStyle(120, 60)),
		Width: 140, Height: 80,
		VerifyIncremental: true, VerifyIncrementalSet: true,
	})
	defer hc.Close()
	hc.Frame()
	requireOracleClean(t, hc)
	initial := observed
	for _, active := range []bool{!initial, initial} {
		before := builds
		hc.win.setActive(active)
		hc.Frame()
		if observed != active || builds == before {
			t.Fatalf("row did not follow WindowActive=%v: observed=%v builds=%d->%d", active, observed, before, builds)
		}
		requireOracleClean(t, hc)
	}
}

func TestVirtualScrollRowDivFocusAndTextHooks(t *testing.T) {
	ctrl := NewScrollController()
	itemRef := NewRef()
	var focused, blurred int
	var typed string
	hc := newTestHeadless(t, corebridge.HeadlessConfig{
		Root: VirtualScroll(VirtualScrollSpec{
			Axis:       ScrollAxisVertical,
			Controller: ctrl,
			ItemCount:  40,
			ItemExtent: 20,
			BuildItem: func(_ *VirtualScrollContext, idx int) Element {
				if idx != 0 {
					return Div()
				}
				return Div().Ref(itemRef).Focusable(true).
					OnFocus(func(*Cx) { focused++ }).
					OnBlur(func(*Cx) { blurred++ }).
					OnTextInput(func(_ *Cx, text string) { typed += text })
			},
		}).Style(vsBoxStyle(120, 60)),
		Width: 140, Height: 80,
		VerifyIncremental: true, VerifyIncrementalSet: true,
	})
	defer hc.Close()
	hc.Frame()
	hc.Focus(uint64(itemRef.NodeID()))
	hc.Settle()
	hc.TypeText("ab")
	hc.Settle()
	if focused != 1 || blurred != 0 || typed != "ab" {
		t.Fatalf("row hooks: focused=%d blurred=%d typed=%q", focused, blurred, typed)
	}
	ctrl.ScrollTo(hc.liveTree().baseCx(), Point{Y: 400}, ScrollOptions{})
	hc.Settle()
	if hc.win.focus.nodeID.Valid() || focused != 1 {
		t.Fatalf("unmounted row kept focus: node=%d focused=%d", hc.win.focus.nodeID, focused)
	}
	hc.TypeText("c")
	if typed != "ab" {
		t.Fatalf("unmounted row still receives text: %q", typed)
	}
	requireOracleClean(t, hc)
}
