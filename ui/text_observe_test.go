package ui

import (
	"errors"
	"fmt"
	"math/rand"
	"strconv"
	"strings"
	"testing"
	"unsafe"

	"github.com/linuxsong/ambi/internal/platform"
)

func TestSemAttrsSize(t *testing.T) {
	if unsafe.Sizeof(uintptr(0)) != 8 {
		t.Skip("size guard targets 64-bit builds")
	}
	if got := unsafe.Sizeof(semAttrs{}); got > 192 {
		t.Fatalf("semAttrs size = %d, want <= 192 (avoid crossing 192B size class)", got)
	}
}

type constStringSource string

func (s constStringSource) Get(ReadContext) string       { return string(s) }
func (s constStringSource) readSource(FrameClock) string { return string(s) }

type obsViewFunc struct {
	Observed
	viewFunc
}

type obsMemoTextSkipRow struct {
	ComponentBase
	Observed
	id    string
	label *Value[string]
}

func (r *obsMemoTextSkipRow) Build(*Cx) Element {
	return Div().ID(r.id).Row().Child(TextFrom(r.label))
}

type obsSiblingComp struct {
	ComponentBase
	onBuild func()
}

func (s *obsSiblingComp) Build(*Cx) Element {
	if s.onBuild != nil {
		s.onBuild()
	}
	return Text("static-sibling").ID("sibText")
}

func TestTextFromTypedNil(t *testing.T) {
	var value *Value[string]
	var derived *Derived[string]
	h := headless(t, newView(func(*Cx) Element {
		return Column(TextFrom(value).ID("value"), TextFrom(derived).ID("derived"),
			TextFrom(constStringSource("valid")).ID("static"))
	}))
	noErrors(t, h)
	for id, want := range map[string]string{"value": "", "derived": "", "static": "valid"} {
		if got := presentedNode(h, id).text; got != want {
			t.Errorf("%s = %q, want %q", id, got, want)
		}
	}
}

func TestTextFromBasicAndPathRebuild(t *testing.T) {
	var title Value[string]
	title.Set("alpha")

	renders := 0
	siblingBuilds := 0
	v := &obsViewFunc{viewFunc: viewFunc{fn: func(cx *Cx) Element {
		renders++
		return Div().ID("root").Column().Child(
			&obsSiblingComp{onBuild: func() { siblingBuilds++ }},
			Div().ID("holder").Row().Child(
				TextFrom(&title).ID("dyn"),
				TextFrom(nil).ID("nilSrc"),
			),
		)
	}}}
	h := NewHeadless(v, HeadlessOptions{Width: 400, Height: 200, verifyIncremental: true})
	defer h.Close()
	noErrors(t, h)

	if n := presentedNode(h, "root/holder/dyn"); n == nil || n.text != "alpha" {
		t.Fatalf("initial dyn text = %+v, want %q", n, "alpha")
	}
	if n := presentedNode(h, "root/holder/nilSrc"); n == nil || n.text != "" {
		t.Fatalf("nil src text = %+v, want empty", n)
	}
	renders0, sib0 := renders, siblingBuilds

	h.Run(func(*App) { title.Set("beta-updated") })
	noErrors(t, h)
	if !h.App().hasWindow(h.w) {
		t.Fatal("window unexpectedly closed")
	}
	if n := presentedNode(h, "root/holder/dyn"); n == nil || n.text != "beta-updated" {
		t.Fatalf("updated dyn text = %+v, want %q", n, "beta-updated")
	}
	if !h.w.verifyNotify && renders != renders0 {
		t.Fatalf("root View Render ran %d -> %d, want 0 re-renders", renders0, renders)
	}
	if !h.w.verifyNotify && siblingBuilds != sib0 {
		t.Fatalf("sibling Component Build ran %d -> %d, want 0 rebuilds", sib0, siblingBuilds)
	}
}

func (a *App) hasWindow(w *windowRuntime) bool {
	found := false
	a.eachRuntime(func(rt *windowRuntime) {
		if rt == w {
			found = true
		}
	})
	return found
}

func TestTextFuncMultiSourceAndBranchSwitching(t *testing.T) {
	var usePrimary Value[bool]
	var primary Value[string]
	var secondary Value[string]
	usePrimary.Set(true)
	primary.Set("P1")
	secondary.Set("S1")

	renders := 0
	v := &obsViewFunc{viewFunc: viewFunc{fn: func(cx *Cx) Element {
		renders++
		return Div().ID("root").Column().Child(
			TextFunc(func(at FrameClock) string {
				if usePrimary.Get(at) {
					return "pri:" + primary.Get(at)
				}
				return "sec:" + secondary.Get(at)
			}).ID("msg"),
		)
	}}}
	h := NewHeadless(v, HeadlessOptions{Width: 400, Height: 200, verifyIncremental: true})
	defer h.Close()
	noErrors(t, h)

	if got := presentedNode(h, "root/msg").text; got != "pri:P1" {
		t.Fatalf("initial = %q, want pri:P1", got)
	}
	renders0 := renders

	// Changing inactive secondary does not wake anything.
	var reuses0 int
	h.do(func() {
		reuses0 = h.w.reusedViews
		secondary.Set("S2")
		h.w.produceFrame(true)
	})
	if h.w.reusedViews != reuses0 {
		t.Fatalf("inactive source triggered rebuild: reused %d -> %d", reuses0, h.w.reusedViews)
	}

	// Switch branch to secondary.
	h.Run(func(*App) { usePrimary.Set(false) })
	noErrors(t, h)
	if got := presentedNode(h, "root/msg").text; got != "sec:S2" {
		t.Fatalf("switched = %q, want sec:S2", got)
	}

	// Now primary has no readers and must not wake the boundary.
	h.do(func() {
		if valueSubscriberCount(&primary.source) != 0 {
			t.Fatalf("primary subs = %d, want 0 after branch switch", valueSubscriberCount(&primary.source))
		}
		primary.Set("P2")
		h.w.produceFrame(true)
	})
	if got := presentedNode(h, "root/msg").text; got != "sec:S2" {
		t.Fatalf("after primary change = %q, want sec:S2", got)
	}
	if !h.w.verifyNotify && renders != renders0 {
		t.Fatalf("root renders changed %d -> %d", renders0, renders)
	}

	// Nil fn panics safely on frame build rollback, keeping the prior frame intact.
	var broken Value[bool]
	vFail := newView(func(cx *Cx) Element {
		if broken.Get(cx) {
			return TextFunc(nil)
		}
		return Text("safe").ID("ok")
	})
	hf := NewHeadless(vFail, HeadlessOptions{Width: 200, Height: 100})
	defer hf.Close()
	noErrors(t, hf)
	hf.Run(func(*App) { broken.Set(true) })
	if errs := hf.Errors(); len(errs) == 0 || !strings.Contains(errs[0].Error(), "TextFunc") {
		t.Fatalf("expected TextFunc nil panic frame error, got %v", errs)
	}
	if n := presentedNode(hf, "ok"); n == nil || n.text != "safe" {
		t.Fatalf("previous frame not preserved after TextFunc(nil): %+v", n)
	}
}

func TestTextFromDerivedAndCutoff(t *testing.T) {
	var raw Value[int]
	raw.Set(10)
	bucket := Derive(func(at ReadContext) string {
		return fmt.Sprintf("bucket-%d", raw.Get(at)/10)
	})
	var selKey Value[SelectedKey[int]]
	k0, _ := NewSelectedKey(0)
	k1, _ := NewSelectedKey(1)
	selKey.Set(k0)
	selector := NewKeySelector(&selKey)
	rowEval := make([]int, 2)

	v := &obsViewFunc{viewFunc: viewFunc{fn: func(*Cx) Element {
		return Div().ID("root").Column().Child(
			TextFrom(bucket).ID("derived"),
			TextFunc(func(at FrameClock) string {
				if cx, ok := at.(*Cx); !ok || !cx.w.rechecking {
					rowEval[0]++
				}
				return fmt.Sprintf("r0=%v", selector.IsSelected(at, 0))
			}).ID("r0"),
			TextFunc(func(at FrameClock) string {
				if cx, ok := at.(*Cx); !ok || !cx.w.rechecking {
					rowEval[1]++
				}
				return fmt.Sprintf("r1=%v", selector.IsSelected(at, 1))
			}).ID("r1"),
		)
	}}}
	h := NewHeadless(v, HeadlessOptions{Width: 400, Height: 200})
	defer h.Close()
	noErrors(t, h)

	var gen0 uint64
	var builds0 int
	h.do(func() { gen0, builds0 = h.w.gen, h.w.rebuiltViews })

	// Same bucket (10 -> 15 -> 19): Derived cuts off invalidation, 0 builds/frames.
	h.do(func() {
		raw.Set(15)
		h.w.produceFrame(true)
		raw.Set(19)
		h.w.produceFrame(true)
		if h.w.gen != gen0 || h.w.rebuiltViews != builds0 {
			t.Fatalf("cutoff caused build/present: gen %d->%d built %d->%d", gen0, h.w.gen, builds0, h.w.rebuiltViews)
		}
	})

	// Crossing bucket updates TextFrom only.
	h.Run(func(*App) { raw.Set(21) })
	noErrors(t, h)
	if got := presentedNode(h, "root/derived").text; got != "bucket-2" {
		t.Fatalf("derived text = %q, want bucket-2", got)
	}

	// Changing selection k0 -> k1 wakes only r0 and r1; derived stayed untouched.
	eval0, eval1 := rowEval[0], rowEval[1]
	h.Run(func(*App) { selKey.Set(k1) })
	noErrors(t, h)
	if presentedNode(h, "root/r0").text != "r0=false" || presentedNode(h, "root/r1").text != "r1=true" {
		t.Fatalf("selector texts = (%q, %q)", presentedNode(h, "root/r0").text, presentedNode(h, "root/r1").text)
	}
	if rowEval[0] != eval0+1 || rowEval[1] != eval1+1 {
		t.Fatalf("selector eval deltas = (%d, %d), want (1, 1)", rowEval[0]-eval0, rowEval[1]-eval1)
	}
}

func TestTextFromWithPaintBindingsAndModifiers(t *testing.T) {
	var label Value[string]
	var fg, bg Value[Color]
	var op Value[float32]
	label.Set("hello")
	fg.Set(RGB(0x112233))
	bg.Set(RGB(0x445566))
	op.Set(0.8)

	textEvals := 0
	v := &obsViewFunc{viewFunc: viewFunc{fn: func(*Cx) Element {
		return Div().ID("root").Column().Child(
			TextFunc(func(at FrameClock) string {
				textEvals++
				return label.Get(at)
			}).ID("combo").
				TextColorFrom(&fg).
				BackgroundFrom(&bg).
				OpacityFrom(&op).
				PaintStyle(func(at FrameClock, s *Style) {
					s.Underline(UnderlineSolid)
				}),
		)
	}}}
	h := NewHeadless(v, HeadlessOptions{Width: 400, Height: 200, verifyIncremental: true})
	defer h.Close()
	noErrors(t, h)

	evalsAfterInit := textEvals
	var rebuilds0 int
	h.do(func() { rebuilds0 = h.w.rebuiltViews })

	// Paint-only changes must not rebuild nodes or re-run TextFunc.
	h.Run(func(*App) {
		fg.Set(RGB(0xabcdef))
		bg.Set(RGB(0x223344))
		op.Set(0.4)
	})
	noErrors(t, h)
	var repainted bool
	var rebuilds1 int
	h.do(func() { repainted, rebuilds1 = h.w.presented.repainted, h.w.rebuiltViews })
	if !repainted || rebuilds1 != rebuilds0 {
		t.Fatalf("paint change triggered rebuild: repainted=%v rebuilds %d->%d", repainted, rebuilds0, rebuilds1)
	}
	if !h.w.verifyNotify && textEvals != evalsAfterInit {
		t.Fatalf("paint change re-evaluated TextFunc %d -> %d", evalsAfterInit, textEvals)
	}

	// Text change rebuilds path and the replacement node preserves paint bindings + colors.
	h.Run(func(*App) { label.Set("world") })
	noErrors(t, h)
	var gotColor Color
	var gotText string
	var hasPaint bool
	h.do(func() {
		n := h.w.presented.byID.get("root/combo")
		gotText = n.text
		gotColor = h.w.presented.effectiveTextColor(n)
		hasPaint = n.hasPaintBindings()
	})
	if gotText != "world" || gotColor != RGB(0xabcdef) || !hasPaint {
		t.Fatalf("after text update: text=%q color=%+v hasPaint=%v", gotText, gotColor, hasPaint)
	}
}

func TestTextFromSelectableStyledAndLayoutResize(t *testing.T) {
	var msg Value[string]
	msg.Set("hello world long text")
	clicks := 0

	v := &obsViewFunc{viewFunc: viewFunc{fn: func(*Cx) Element {
		return Div().ID("root").Column().AlignItems(Start).Child(
			TextFrom(&msg).ID("sel").Selectable().Bold().FontSize(16).
				Label("Accessible text").
				HoverStyle(func(s *Style) { s.Background(RGB(0xeeeeee)) }).
				OnClick(func(*Cx, TextClickEvent) { clicks++ }),
		)
	}}}
	h := NewHeadless(v, HeadlessOptions{Width: 400, Height: 200, ManualClock: true, verifyIncremental: true})
	defer h.Close()
	noErrors(t, h)

	w1 := presentedNode(h, "root/sel").bounds.Width
	if n := presentedNode(h, "root/sel"); !n.hasLabel || n.label != "Accessible text" || !n.selectable {
		t.Fatalf("unexpected text node flags: %+v", n)
	}

	// Select word and copy.
	pt := selectableTextPoint(h, "root/sel", 0, 1)
	h.ClickAt(pt.X, pt.Y)
	h.do(func() {
		h.w.pointer(platform.PointerEvent{Phase: platform.PointerDown, Button: platform.PointerButtonPrimary, X: pt.X, Y: pt.Y, Clicks: 2})
		h.w.pointer(platform.PointerEvent{Phase: platform.PointerUp, Button: platform.PointerButtonPrimary, X: pt.X, Y: pt.Y, Clicks: 2})
	})
	_ = clicks
	_ = h.App().WriteClipboard(DataPackage{})
	must(t, h.Press("mod-c"))
	if got := h.Clipboard(); got != "hello" {
		t.Fatalf("copied %q, want %q", got, "hello")
	}

	// Shortening text shrinks layout bounds and clamps/survives selection safely.
	h.Run(func(*App) { msg.Set("hi") })
	noErrors(t, h)
	w2 := presentedNode(h, "root/sel").bounds.Width
	if !(w2 < w1) {
		t.Fatalf("text width did not shrink on shorter text: %v -> %v", w1, w2)
	}

	// Click still works after local rebuild (advance past double-click interval).
	h.Advance(textClickTestInterval)
	clicks0 := clicks
	pt2 := presentedNode(h, "root/sel").bounds
	h.ClickAt(pt2.X+pt2.Width/2, pt2.Y+pt2.Height/2)
	h.Advance(textClickTestInterval)
	noErrors(t, h)
	if clicks <= clicks0 {
		t.Fatalf("OnClick did not fire on TextFrom after local rebuild: clicks=%d->%d", clicks0, clicks)
	}
}

func TestTextFromAndObserveInContainers(t *testing.T) {
	var btnText Value[string]
	var dlgText Value[string]
	var popText Value[string]
	var openDlg, openPop Value[bool]
	btnText.Set("Save")
	dlgText.Set("Dialog v1")
	popText.Set("Pop v1")

	const totalRows = 60
	rowVals := make([]Value[string], totalRows)
	items := make([]int, totalRows)
	for i := range totalRows {
		rowVals[i].Set(fmt.Sprintf("item-%d", i))
		items[i] = i
	}
	model := Slice(items, func(i int) string { return fmt.Sprint(i) })

	v := &obsViewFunc{viewFunc: viewFunc{fn: func(cx *Cx) Element {
		btn := Div().ID("btn").Role(RoleButton).Child(TextFrom(&btnText).ID("btnLabel"))
		var pop, dlg Element
		if openPop.Get(cx) {
			pop = Popover("pop").Content(Observe(func(cx *Cx) Element {
				return Text(popText.Get(cx)).ID("popText")
			}))
		}
		if openDlg.Get(cx) {
			dlg = Dialog("dlg").Content(TextFrom(&dlgText).ID("dlgText"))
		}
		list := List("list", model, func(cx *Cx, _ int, i int) Element {
			return Div().ID(fmt.Sprintf("row-%d", i)).Height(24).Child(TextFrom(&rowVals[i]).ID("txt"))
		}).Height(120).RowHeight(24)
		return Div().ID("root").Column().Child(btn, pop, dlg, list)
	}}}
	h := NewHeadless(v, HeadlessOptions{Width: 400, Height: 300, verifyIncremental: true})
	defer h.Close()
	noErrors(t, h)

	// Container inside Button updates via rebuild/fallback cleanly.
	h.Run(func(*App) { btnText.Set("Commit") })
	noErrors(t, h)
	if n := presentedNode(h, "root/btn/btnLabel"); n == nil || n.text != "Commit" {
		t.Fatalf("button text = %+v, want Commit", n)
	}

	// Open Popover & Dialog, then mutate inner observables.
	h.Run(func(*App) {
		openPop.Set(true)
		openDlg.Set(true)
	})
	noErrors(t, h)
	h.Run(func(*App) {
		popText.Set("Pop v2")
		dlgText.Set("Dialog v2")
	})
	noErrors(t, h)

	// List offscreen rows remain unsubscribed; after scrolling away, row 0 drops readers.
	if subs := valueSubscriberCount(&rowVals[totalRows-1].source); subs != 0 {
		t.Fatalf("offscreen row subscriber count = %d, want 0", subs)
	}
	if subs := valueSubscriberCount(&rowVals[0].source); subs == 0 {
		t.Fatal("visible row 0 has 0 subscribers")
	}
	h.Run(func(*App) {
		h.w.state("root/list").setScrollY(float32((totalRows - 6) * 24))
		h.w.invalidate(v)
	})
	noErrors(t, h)
	if subs := valueSubscriberCount(&rowVals[0].source); subs != 0 {
		t.Fatalf("scrolled-out row 0 retained %d subscribers, want 0", subs)
	}
	h.Run(func(*App) { rowVals[totalRows-1].Set("item-last-updated") })
	noErrors(t, h)
	if n := presentedNode(h, fmt.Sprintf("root/list/%d/row-%d/txt", totalRows-1, totalRows-1)); n == nil || n.text != "item-last-updated" {
		t.Fatalf("scrolled-in list row text = %+v, want item-last-updated", n)
	}
}

func TestObserveBasicAndNested(t *testing.T) {
	var outerVal, innerVal Value[int]
	var show Value[bool]
	outerVal.Set(1)
	innerVal.Set(10)
	show.Set(true)

	rootRenders, outerObsBuilds, innerObsBuilds := 0, 0, 0
	v := &obsViewFunc{viewFunc: viewFunc{fn: func(*Cx) Element {
		rootRenders++
		return Div().ID("root").Column().Child(
			Observe(func(cx *Cx) Element {
				outerObsBuilds++
				o := outerVal.Get(cx)
				var nested Element
				if show.Get(cx) {
					nested = Observe(func(cx *Cx) Element {
						innerObsBuilds++
						return Text(fmt.Sprintf("inner=%d", innerVal.Get(cx))).ID("inner")
					})
				}
				return Div().ID("outerBox").Column().Child(
					Text(fmt.Sprintf("outer=%d", o)).ID("outer"),
					nested,
				)
			}),
		)
	}}}
	h := NewHeadless(v, HeadlessOptions{Width: 400, Height: 200, verifyIncremental: true})
	defer h.Close()
	noErrors(t, h)

	r0, o0 := rootRenders, outerObsBuilds
	h.Run(func(*App) { innerVal.Set(20) })
	noErrors(t, h)
	if got := presentedNode(h, "root/outerBox/inner").text; got != "inner=20" {
		t.Fatalf("inner = %q, want inner=20", got)
	}
	if !h.w.verifyNotify && (rootRenders != r0 || outerObsBuilds != o0) {
		t.Fatalf("inner change triggered parent: root %d->%d outerObs %d->%d", r0, rootRenders, o0, outerObsBuilds)
	}

	// Hide nested Observe; innerVal loses all readers and stops rebuilding.
	h.Run(func(*App) { show.Set(false) })
	noErrors(t, h)
	if valueSubscriberCount(&innerVal.source) != 0 {
		t.Fatalf("hidden inner Observe retained subscribers = %d", valueSubscriberCount(&innerVal.source))
	}
	i0 := innerObsBuilds
	h.Run(func(*App) { innerVal.Set(30) })
	noErrors(t, h)
	if !h.w.verifyNotify && innerObsBuilds != i0 {
		t.Fatalf("hidden Observe rebuilt %d -> %d", i0, innerObsBuilds)
	}

	// Restore nested Observe: shows latest 30.
	h.Run(func(*App) { show.Set(true) })
	noErrors(t, h)
	if got := presentedNode(h, "root/outerBox/inner").text; got != "inner=30" {
		t.Fatalf("restored inner = %q, want inner=30", got)
	}

	// Nil Observe panics on frame build rollback without dropping the previous frame.
	var broken Value[bool]
	vf := newView(func(cx *Cx) Element {
		if broken.Get(cx) {
			return Observe(nil)
		}
		return Text("ok").ID("ok")
	})
	hf := NewHeadless(vf, HeadlessOptions{Width: 200, Height: 100})
	defer hf.Close()
	noErrors(t, hf)
	hf.Run(func(*App) { broken.Set(true) })
	if errs := hf.Errors(); len(errs) == 0 || !strings.Contains(errs[0].Error(), "Observe") {
		t.Fatalf("expected Observe nil panic error, got %v", errs)
	}
	if n := presentedNode(hf, "ok"); n == nil || n.text != "ok" {
		t.Fatalf("previous frame lost after Observe(nil): %+v", n)
	}
}

func TestObserveParentRerenderAndSkipInteraction(t *testing.T) {
	// 1. Plain Render re-renders with captured Go local: Observe MUST re-run, not skip.
	localCount := 1
	var innerObsVal Value[string]
	innerObsVal.Set("obsA")
	plainParent := newView(func(*Cx) Element {
		captured := localCount
		return Div().ID("root").Column().Child(
			Observe(func(cx *Cx) Element {
				return Text(fmt.Sprintf("%d:%s", captured, innerObsVal.Get(cx))).ID("txt")
			}),
		)
	})
	hp := NewHeadless(plainParent, HeadlessOptions{Width: 300, Height: 150, verifyIncremental: true})
	defer hp.Close()
	noErrors(t, hp)
	hp.Run(func(a *App) {
		localCount = 2
		hp.w.invalidate(plainParent)
	})
	noErrors(t, hp)
	if got := presentedNode(hp, "root/txt").text; got != "2:obsA" {
		t.Fatalf("Observe missed captured parent local: got %q, want 2:obsA", got)
	}

	// 2. Memo & Observed skip parents keep inner TextFrom / Observe subscriptions live.
	var memoKey, parentPlain Value[int]
	var innerText, innerBoxText Value[string]
	innerText.Set("t1")
	innerBoxText.Set("b1")
	memoBuilds := 0
	parent := &obsViewFunc{viewFunc: viewFunc{fn: func(cx *Cx) Element {
		k := memoKey.Get(cx)
		_ = parentPlain.Get(cx)
		return Div().ID("root").Column().Child(
			Memo(k, func(mcx *Cx) Element {
				if !mcx.w.rechecking {
					memoBuilds++
				}
				return Div().ID("memoBox").Column().Child(
					TextFrom(&innerText).ID("mt"),
					Observe(func(cx *Cx) Element {
						return Text(innerBoxText.Get(cx)).ID("mo")
					}),
				)
			}),
			&obsMemoTextSkipRow{id: "obsRow", label: &innerText},
		)
	}}}
	hm := NewHeadless(parent, HeadlessOptions{Width: 400, Height: 200, verifyIncremental: true})
	defer hm.Close()
	noErrors(t, hm)

	// Re-rendering parent without changing memo key skips Memo & Observed row while keeping inner subs.
	mb0 := memoBuilds
	hm.Run(func(*App) { parentPlain.Set(1) })
	noErrors(t, hm)
	if memoBuilds != mb0 {
		t.Fatalf("Memo rebuilt when key unchanged: %d -> %d", mb0, memoBuilds)
	}
	hm.Run(func(*App) {
		innerText.Set("t2")
		innerBoxText.Set("b2")
	})
	noErrors(t, hm)
	if presentedNode(hm, "root/memoBox/mt").text != "t2" ||
		presentedNode(hm, "root/memoBox/mo").text != "b2" ||
		presentedNode(hm, "root/obsRow/txt") != nil && presentedNode(hm, "root/obsRow/txt").text != "t2" {
		if got := presentedNode(hm, "root/memoBox/mt").text; got != "t2" {
			t.Fatalf("Memo inner TextFrom = %q, want t2", got)
		}
		if got := presentedNode(hm, "root/memoBox/mo").text; got != "b2" {
			t.Fatalf("Memo inner Observe = %q, want b2", got)
		}
	}
	if !hm.w.verifyNotify && memoBuilds != mb0 {
		t.Fatalf("inner source change rebuilt enclosing Memo: %d -> %d", mb0, memoBuilds)
	}
	// Verify obsRow updated too.
	var obsRowText string
	hm.do(func() { obsRowText = hm.w.presented.byID.get("root/obsRow").children[0].text })
	if obsRowText != "t2" {
		t.Fatalf("Observed row inner TextFrom = %q, want t2", obsRowText)
	}

	// Changing memoKey rebuilds Memo and cleans up old inner subscriber counts (remains 1 for mt + 1 for obsRow).
	hm.Run(func(*App) { memoKey.Set(1) })
	noErrors(t, hm)
	if valueSubscriberCount(&innerBoxText.source) != 1 || valueSubscriberCount(&innerText.source) != 2 {
		t.Fatalf("unexpected subscriber counts after Memo rebuild: box=%d text=%d",
			valueSubscriberCount(&innerBoxText.source), valueSubscriberCount(&innerText.source))
	}
}

func TestObserveCxEnvKeyedStateAndNotifyVerify(t *testing.T) {
	var tick Value[int]
	var missingField int
	type obsCounterState struct {
		seen int
	}

	// Part A: Cx.ID, KeyedState, Cx.WindowSize, Cx.MeasureText, Cx.LayoutDirection.
	v := &obsViewFunc{viewFunc: viewFunc{fn: func(*Cx) Element {
		return Div().ID("root").LayoutDirection(LayoutDirectionRightToLeft).Column().Child(
			Observe(func(cx *Cx) Element {
				st := KeyedState[obsCounterState](cx, "local")
				if st.seen == 0 {
					st.seen = 1
				}
				ws := cx.WindowSize()
				sz := cx.MeasureText("ABC", TextStyle{Size: 14})
				_ = tick.Get(cx)
				return Div().ID("box").Column().Child(
					Text(fmt.Sprintf("%s|%.0f|%v|%.0f|%d", cx.ID("leaf"), ws.Width, cx.LayoutDirection(), sz.Width, st.seen)).ID("leaf"),
				)
			}),
		)
	}}}
	h := NewHeadless(v, HeadlessOptions{Width: 420, Height: 200, verifyIncremental: true, verifyNotify: true})
	defer h.Close()
	noErrors(t, h)
	got := presentedNode(h, "root/box/leaf").text
	wantPrefix420 := fmt.Sprintf("root/leaf|420|%d|", LayoutDirectionRightToLeft)
	if !strings.HasPrefix(got, wantPrefix420) || !strings.HasSuffix(got, "|1") {
		t.Fatalf("Observe env/KeyedState output = %q (want prefix %q)", got, wantPrefix420)
	}
	h.Resize(512, 200, 1)
	noErrors(t, h)
	wantPrefix512 := fmt.Sprintf("root/leaf|512|%d|", LayoutDirectionRightToLeft)
	if got512 := presentedNode(h, "root/box/leaf").text; !strings.HasPrefix(got512, wantPrefix512) {
		t.Fatalf("Observe missed WindowSize update: %q", got512)
	}

	// Part B: Verify AMBI_VERIFY_NOTIFY catches missing Notify inside Observe without false positives on TextFrom/TextFunc.
	var safeStr Value[string]
	safeStr.Set("clean")
	vn := newView(func(*Cx) Element {
		return Div().ID("root").Column().Child(
			TextFrom(&safeStr).ID("tf"),
			TextFunc(func(at FrameClock) string { return "fn:" + safeStr.Get(at) }).ID("tfn"),
			Observe(func(cx *Cx) Element {
				return Text(fmt.Sprintf("missing=%d|%s", missingField, safeStr.Get(cx))).ID("obs")
			}),
		)
	})
	hn := NewHeadless(vn, HeadlessOptions{Width: 300, Height: 120, verifyNotify: true})
	defer hn.Close()
	noErrors(t, hn)
	hn.Run(func(*App) { safeStr.Set("updated") })
	noErrors(t, hn)

	hn.Run(func(*App) {
		missingField = 99
		safeStr.Set("trigger") // causes Observe / frame activity while missingField changed outside Notify
	})
	// Re-check with an Observed view where Observe captures missingField.
	missingObs := 1
	vMiss := &obsViewFunc{viewFunc: viewFunc{fn: func(*Cx) Element {
		return Div().ID("root").Column().Child(
			Observe(func(*Cx) Element {
				return Text(strconv.Itoa(missingObs)).ID("m")
			}),
		)
	}}}
	hm := NewHeadless(vMiss, HeadlessOptions{Width: 200, Height: 100, verifyNotify: true})
	defer hm.Close()
	noErrors(t, hm)
	hm.Run(func(*App) {
		missingObs = 2 // modified without Notify
		hm.w.markDirty()
	})
	if errs := hm.Errors(); len(errs) == 0 {
		t.Fatal("verifyNotify failed to catch missing Notify inside Observe")
	}
}

func TestTextFromAndObserveFailureRollbackAndWindowClose(t *testing.T) {
	// 1. First frame fails after creating TextFrom / Observe in the same frame:
	// uncommitted subscriptions must be discarded with zero leaks.
	var firstText, firstObs Value[string]
	var failFirst Value[bool]
	firstText.Set("initText")
	firstObs.Set("initObs")
	failFirst.Set(true)
	vFirstFail := &obsViewFunc{viewFunc: viewFunc{fn: func(cx *Cx) Element {
		if failFirst.Get(cx) {
			return Div().ID("root").Column().Child(
				TextFrom(&firstText).ID("tf"),
				Observe(func(cx *Cx) Element { return Text(firstObs.Get(cx)).ID("ob") }),
				Fail(errors.New("first-frame-boom")),
			)
		}
		return Text("recovered").ID("ok")
	}}}
	hf := NewHeadless(vFirstFail, HeadlessOptions{Width: 300, Height: 150})
	defer hf.Close()
	if errs := hf.Errors(); len(errs) == 0 {
		t.Fatal("expected initial frame error")
	}
	if valueSubscriberCount(&firstText.source) != 0 || valueSubscriberCount(&firstObs.source) != 0 {
		t.Fatalf("failed first frame leaked subscribers: text=%d obs=%d",
			valueSubscriberCount(&firstText.source), valueSubscriberCount(&firstObs.source))
	}

	// 2. Committed frame fails on subsequent TextFrom/Observe update (reading extraVal
	// before failing): old committed subscriptions stay intact, extraVal stays
	// unsubscribed, and a later Value.Set recovers and presents the new frame.
	var textVal, obsVal, extraVal Value[string]
	var failMode Value[bool]
	textVal.Set("initText")
	obsVal.Set("initObs")
	extraVal.Set("extra")
	v := &obsViewFunc{viewFunc: viewFunc{fn: func(cx *Cx) Element {
		return Div().ID("root").Column().Child(
			TextFrom(&textVal).ID("tf"),
			Observe(func(cx *Cx) Element {
				if failMode.Get(cx) {
					_ = extraVal.Get(cx)
					return Fail(errors.New("second-frame-boom"))
				}
				return Text(obsVal.Get(cx)).ID("ob")
			}),
		)
	}}}
	h := NewHeadless(v, HeadlessOptions{Width: 300, Height: 150})
	defer h.Close()
	noErrors(t, h)
	if valueSubscriberCount(&textVal.source) != 1 || valueSubscriberCount(&obsVal.source) != 1 {
		t.Fatalf("unexpected committed subscribers: text=%d obs=%d",
			valueSubscriberCount(&textVal.source), valueSubscriberCount(&obsVal.source))
	}

	var presentedBefore *frame
	h.do(func() { presentedBefore = h.w.presented })
	h.Run(func(*App) { failMode.Set(true) })
	h.do(func() {
		if h.w.presented != presentedBefore {
			t.Fatal("failed frame replaced presented frame")
		}
	})
	if errs := h.Errors(); len(errs) == 0 {
		t.Fatal("expected second frame error")
	}
	if valueSubscriberCount(&extraVal.source) != 0 || valueSubscriberCount(&obsVal.source) != 1 {
		t.Fatalf("failed frame corrupted subscribers: extra=%d obs=%d",
			valueSubscriberCount(&extraVal.source), valueSubscriberCount(&obsVal.source))
	}

	h.mu.Lock()
	h.errs = h.errs[:0]
	h.mu.Unlock()
	h.Run(func(*App) {
		failMode.Set(false)
		textVal.Set("recoveredText")
		obsVal.Set("recoveredObs")
	})
	noErrors(t, h)
	if presentedNode(h, "root/tf").text != "recoveredText" || presentedNode(h, "root/ob").text != "recoveredObs" {
		t.Fatal("recovery after failed frame did not present new values")
	}

	// 3. Close second window in the same App while keeping Value variables alive: 0 leaked readers.
	var win *windowRuntime
	h.Run(func(a *App) { win = a.openHeadless(WindowOptions{Width: 300, Height: 150}, v) })
	noErrors(t, h)
	if valueSubscriberCount(&textVal.source) != 2 || valueSubscriberCount(&obsVal.source) != 2 {
		t.Fatalf("second window did not subscribe: text=%d obs=%d",
			valueSubscriberCount(&textVal.source), valueSubscriberCount(&obsVal.source))
	}
	h.Run(func(*App) { win.closeRuntime() })
	if valueSubscriberCount(&textVal.source) != 1 || valueSubscriberCount(&obsVal.source) != 1 {
		t.Fatalf("closed window retained subscribers: text=%d obs=%d",
			valueSubscriberCount(&textVal.source), valueSubscriberCount(&obsVal.source))
	}
}

func TestTextFromConstSourceNoBoundaryPromotion(t *testing.T) {
	v := &obsViewFunc{viewFunc: viewFunc{fn: func(*Cx) Element {
		return Div().ID("root").Column().Child(
			TextFrom(constStringSource("const-src")).ID("c1"),
			TextFunc(func(FrameClock) string { return "const-fn" }).ID("c2"),
			Observe(func(*Cx) Element { return Text("const-obs").ID("c3") }),
		)
	}}}
	h := NewHeadless(v, HeadlessOptions{Width: 300, Height: 120})
	defer h.Close()
	noErrors(t, h)
	h.do(func() {
		e := h.w.views[v]
		if e.build != nil && len(e.build.views) != 0 {
			t.Fatalf("non-observable boundaries promoted %d views caches, want 0", len(e.build.views))
		}
		if len(h.w.values.readers) != 0 {
			t.Fatalf("non-observable boundaries created %d value readers, want 0", len(h.w.values.readers))
		}
	})
}

func TestTextObserveRandomChanges(t *testing.T) {
	rng := rand.New(rand.NewSource(20261130))
	const rows = 12
	labels := make([]Value[string], rows)
	colors := make([]Value[Color], rows)
	for i := range rows {
		labels[i].Set(fmt.Sprintf("L%d:0", i))
		colors[i].Set(RGB(uint32(0x203040 + i*0x050505)))
	}
	var showTail Value[bool]
	var mode Value[int]
	var failStep Value[bool]
	showTail.Set(true)

	root := &obsViewFunc{viewFunc: viewFunc{fn: func(cx *Cx) Element {
		if failStep.Get(cx) {
			return Fail(errors.New("fuzz error"))
		}
		col := Div().ID("scroll").Column().OverflowYScroll().Size(240)
		n := rows
		if !showTail.Get(cx) {
			n = rows / 2
		}
		m := mode.Get(cx)
		for i := range n {
			idx := i
			var child Element
			switch (idx + m) % 3 {
			case 0:
				child = TextFrom(&labels[idx]).ID("txt").TextColorFrom(&colors[idx])
			case 1:
				child = TextFunc(func(at FrameClock) string {
					return "fn:" + labels[idx].Get(at)
				}).ID("txt").BackgroundFrom(&colors[idx])
			default:
				child = Observe(func(cx *Cx) Element {
					if idx%2 == 1 && !showTail.Get(cx) {
						return nil
					}
					return Text("obs:" + labels[idx].Get(cx)).ID("txt").TextColorFrom(&colors[idx])
				})
			}
			col.Child(Div().ID(fmt.Sprintf("r%d", idx)).Height(36).Shrink(0).Child(child))
		}
		return col
	}}}
	h := NewHeadless(root, HeadlessOptions{Width: 240, Height: 240, verifyIncremental: true})
	defer h.Close()
	noErrors(t, h)

	const steps = 10000
	h.do(func() {
		for step := range steps {
			switch rng.Intn(7) {
			case 0, 1:
				i := rng.Intn(rows)
				labels[i].Set(fmt.Sprintf("L%d:%d", i, step))
			case 2:
				i := rng.Intn(rows)
				colors[i].Set(RGB(uint32(0x100000 + step*17 + i)))
			case 3:
				showTail.Set(rng.Intn(4) != 0)
			case 4:
				mode.Set(rng.Intn(3))
			case 5:
				y := float32(rng.Intn(5) * 36)
				h.w.state("scroll").setScrollY(y)
				h.w.invalidate(root)
			case 6:
				failStep.Set(true)
				h.w.produceFrame(true)
				h.mu.Lock()
				h.errs = h.errs[:0]
				h.mu.Unlock()
				failStep.Set(false)
			}
			h.w.produceFrame(true)
			h.mu.Lock()
			var errs []error
			if len(h.errs) != 0 {
				errs = append([]error(nil), h.errs...)
			}
			h.mu.Unlock()
			if len(errs) != 0 {
				t.Fatalf("step %d unexpected errors: %v", step, errs)
			}
		}
	})
}
