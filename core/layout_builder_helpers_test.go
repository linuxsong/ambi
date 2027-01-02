package core

import (
	"testing"
)

// runVerifiedFrame checks the mutation frame before a later idle frame can
// replace its verification result.
func runVerifiedFrame(t *testing.T, hc *headlessCore, stage string, mutate func()) {
	t.Helper()
	hc.Run(func(any) { mutate() })
	if errs := hc.Errors(); len(errs) != 0 {
		t.Fatalf("%s: unexpected errors after mutation frame: %v", stage, errs)
	}
	hc.Frame()
	if errs := hc.Errors(); len(errs) != 0 {
		t.Fatalf("%s: unexpected errors after idle frame: %v", stage, errs)
	}
}

func lbTestBox(id string, w float32) Element {
	return Div().ID(id).Style(NewStyle().Width(w).Height(10).Build())
}

type lbTestComp struct {
	id   string
	read func(rc ReadContext) float32
}

func (c *lbTestComp) Build(cx *Cx) Element { return lbTestBox(c.id, c.read(cx)) }

func lbTestMount(id string, read func(rc ReadContext) float32) Element {
	return Mount(func(*InitContext) *lbTestComp { return &lbTestComp{id: id, read: read} })
}

func lbTestFunc(id string, read func(cx *Cx) float32) Element {
	return Func(func(cx *Cx) Element { return lbTestBox(id, read(cx)) })
}

// countingLB wraps body in a LayoutBuilder whose constraints never change, so any
// descendant-only update is applied by Path 2 and never re-runs the builder.
func countingLB(builds *int, body func(cx *Cx) Element) Element {
	return LayoutBuilder(func(cx *Cx, _ BoxConstraints) Element {
		if !IsVerifyReadOnly(cx) {
			*builds++
		}
		return body(cx)
	}).ID("lb").Style(NewStyle().Width(200).Height(100).Build())
}

// runChangingFrame applies act and runs exactly one frame. It deliberately
// reads lastVerifyErr before any further Frame() so an idle frame cannot
// overwrite the changing frame's verdict.
func runChangingFrame(t *testing.T, hc *headlessCore, label string, act func()) {
	t.Helper()
	hc.Run(func(any) { act() })
	if err := hc.win.pipeline.lastVerifyErr; err != nil {
		t.Fatalf("%s: changing frame oracle mismatch: %v", label, err)
	}
	if errs := hc.Errors(); len(errs) != 0 {
		t.Fatalf("%s: changing frame errors: %v", label, errs)
	}
}

// requireSettled asserts that the last frame verified cleanly and left no
// work behind that would keep waking an idle window.
func requireSettled(t *testing.T, hc *headlessCore, label string) {
	t.Helper()
	p := hc.win.pipeline
	if err := p.lastVerifyErr; err != nil {
		t.Fatalf("%s: oracle mismatch: %v", label, err)
	}
	if p.hasUnsettledFrameWork() {
		t.Fatalf("%s: frame left unsettled work: root.dirty=%#x", label, p.tree.rootNode().dirty&framePhaseDirtyMask)
	}
}

func runSettled(t *testing.T, hc *headlessCore, label string, act func()) {
	t.Helper()
	hc.Run(func(any) { act() })
	requireSettled(t, hc, label)
	hc.Frame()
	requireSettled(t, hc, label+" (idle)")
}

// verifyModes runs a case with and without the Oracle, so a settling bug shows up as
// production work and not only as a verification mismatch.
var verifyModes = map[string]bool{"oracle": true, "production": false}

func fixedBoxStyle(w, h float32, hidden bool) Style {
	return NewStyle().Width(w).Height(h).Hidden(hidden).Build()
}

func plainLB(body func(cx *Cx) Element) Element {
	return LayoutBuilder(func(cx *Cx, _ BoxConstraints) Element { return body(cx) }).
		Style(NewStyle().Width(100).Height(20).Build())
}

// plainSizedLB is as large as its content.
func plainSizedLB(content func() Element) Element {
	return LayoutBuilder(func(*Cx, BoxConstraints) Element { return content() }).Style(NewStyle().Shrink(0).Build())
}

func lbTestRows(items int, build func(index int) Element) Element {
	return VirtualScroll(VirtualScrollSpec{
		Axis: ScrollAxisVertical, ItemCount: items, ItemExtent: 20,
		BuildItem: func(_ *VirtualScrollContext, index int) Element { return build(index) },
	}).Style(NewStyle().Width(100).Height(40).Build())
}

// invalidGridStyle fails layout validation, so the scope it roots is never laid out.
func invalidGridStyle() Style {
	return NewStyle().Width(120).Height(60).Grid().GridColumns(TrackMinMax(TrackFixed(10), TrackFixed(5))).Build()
}

func firstRowEntry(t *testing.T, hc *headlessCore) *virtualRowEntry {
	t.Helper()
	vc := findFirstKind(hc.win.pipeline.tree.rootNode(), kindVirtualScroll).virtualCold()
	if len(vc.mountedRows) != 1 {
		t.Fatalf("mounted rows = %d, want 1", len(vc.mountedRows))
	}
	return &vc.mountedRows[0]
}

func panicPaintWhen(on bool) PaintBindings {
	if !on {
		return PaintBindings{}
	}
	return PaintBindings{Style: func(FrameClock, *PaintStyleBuilder) { panic("fallback style") }}
}

// gridHosts place content in every scope that reports a layout error of its own.
func gridHosts() map[string]func(content Element) Element {
	anchorRef := NewRef()
	return map[string]func(content Element) Element{
		"main": func(content Element) Element { return content },
		"overlay": func(content Element) Element {
			return Column(
				Div().Ref(anchorRef).Style(fixedBoxStyle(40, 20, false)),
				Overlay(OverlaySpec{AnchorRef: anchorRef, Placement: OverlayBelow, Content: func(*Cx) Element { return content }}),
			)
		},
	}
}

func gridStyleInvalidWhen(bad bool) Style {
	if bad {
		return invalidGridStyle()
	}
	return fixedBoxStyle(120, 60, false)
}

// nestPlainLBs wraps inner in depth nested builders.
func nestPlainLBs(depth int, inner func() Element) Element {
	if depth == 0 {
		return inner()
	}
	return plainLB(func(*Cx) Element { return nestPlainLBs(depth-1, inner) })
}
