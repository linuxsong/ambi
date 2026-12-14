package ui

import (
	"fmt"
	"math"
	"math/rand"
	"reflect"
	"strings"
	"testing"
	"time"
	"unsafe"
)

func obsNoErrors(t *testing.T, h *Headless) {
	t.Helper()
	if errs := h.Errors(); len(errs) != 0 {
		t.Fatalf("unexpected errors: %v", errs)
	}
}

func obsNoNewErrors(t *testing.T, h *Headless, before int) {
	t.Helper()
	if errs := h.Errors(); len(errs) != before {
		t.Fatalf("unexpected new errors (had %d): %v", before, errs[before:])
	}
}

var obsBuildCounts [32]int

func resetObsCounts() { clear(obsBuildCounts[:]) }

func bumpObsCount(id int, cx *Cx) {
	if !cx.w.rechecking && id >= 0 && id < len(obsBuildCounts) {
		obsBuildCounts[id]++
	}
}

type obsPureInner struct {
	flag bool
	code uint16
}

type obsPureComp struct {
	ComponentBase
	Observed
	IDTag  string
	Count  int
	ratio  float64
	neg    float64
	cplx   complex128
	fixed  [2]int32
	nested obsPureInner
	valPtr *Value[int]
	drvPtr *Derived[int]
	selPtr *KeySelector[string]
	onTap  func(*Cx)
}

func (c *obsPureComp) Build(cx *Cx) Element {
	v := 0
	if c.valPtr != nil {
		v = c.valPtr.Get(cx)
	}
	return Text(fmt.Sprintf("%s:%d:%.1f:%d", c.IDTag, c.Count, c.ratio, v)).ID(c.IDTag)
}

func TestObservedSkipHotPathZeroAllocs(t *testing.T) {
	var v Value[int]
	var s Value[SelectedKey[string]]
	sel := NewKeySelector(&s)
	drv := Derive(func(at ReadContext) int { return v.Get(at) + 1 })
	plan := observedPropPlanFor(reflect.TypeFor[*obsPureComp]())
	if !plan.skippable {
		t.Fatal("obsPureComp should be skippable")
	}
	a := &obsPureComp{
		IDTag:  "r",
		Count:  7,
		ratio:  1.5,
		neg:    math.Copysign(0, -1),
		cplx:   complex(1, 2),
		fixed:  [2]int32{3, 4},
		nested: obsPureInner{flag: true, code: 9},
		valPtr: &v,
		drvPtr: drv,
		selPtr: sel,
	}
	snap := plan.snapshot(a)
	b := &obsPureComp{
		IDTag:  "r",
		Count:  7,
		ratio:  1.5,
		neg:    0.0, // -0.0 == +0.0
		cplx:   complex(1, 2),
		fixed:  [2]int32{3, 4},
		nested: obsPureInner{flag: true, code: 9},
		valPtr: &v,
		drvPtr: drv,
		selPtr: sel,
	}
	if !plan.sameProps(snap, b) {
		t.Fatal("equivalent props should compare equal")
	}
	allocs := testing.AllocsPerRun(200, func() {
		if !plan.sameProps(snap, b) {
			t.Fatal("unexpected inequality")
		}
	})
	if allocs != 0 {
		t.Fatalf("plan.sameProps allocs = %v, want 0", allocs)
	}
	b.nested.code = 10
	if plan.sameProps(snap, b) {
		t.Fatal("changed unexported nested field should not compare equal")
	}
	t.Logf("Cx=%d builder=%d ops=%d", unsafe.Sizeof(Cx{}), unsafe.Sizeof(builder{}), len(plan.ops))
}

type obsMutableInPlaceComp struct {
	ComponentBase
	Observed
	label     string
	score     float64
	counterID int
}

func (c *obsMutableInPlaceComp) Build(cx *Cx) Element {
	bumpObsCount(c.counterID, cx)
	return Text(fmt.Sprintf("%s:%.1f", c.label, c.score)).ID("card")
}

func TestObservedSkipPureValuesInPlaceMutationAndNaN(t *testing.T) {
	resetObsCounts()
	card := &obsMutableInPlaceComp{label: "v1", score: 1.0, counterID: 0}
	tick := 0
	root := newView(func(*Cx) Element {
		return Div().ID("root").Column().Child(
			Text(fmt.Sprint(tick)).ID("tick"),
			card,
		)
	})
	h := headless(t, root)
	obsNoErrors(t, h)
	if obsBuildCounts[0] != 1 || presentedNode(h, "root/card").text != "v1:1.0" {
		t.Fatalf("initial builds=%d text=%q", obsBuildCounts[0], presentedNode(h, "root/card").text)
	}

	// Re-render parent without changing card props: skips Build.
	h.Run(func(*App) { tick = 1; h.w.invalidate(root) })
	obsNoErrors(t, h)
	if obsBuildCounts[0] != 1 {
		t.Fatalf("unchanged card rebuilt: builds=%d", obsBuildCounts[0])
	}

	// Mutate card in place while returning the SAME pointer: snapshot must catch the diff!
	h.Run(func(*App) {
		tick = 2
		card.label = "v2"
		h.w.invalidate(root)
	})
	obsNoErrors(t, h)
	if obsBuildCounts[0] != 2 || presentedNode(h, "root/card").text != "v2:1.0" {
		t.Fatalf("in-place mutation did not rebuild: builds=%d text=%q", obsBuildCounts[0], presentedNode(h, "root/card").text)
	}

	// Set NaN float64: NaN != NaN, so every owner re-render rebuilds conservatively.
	h.Run(func(*App) {
		card.score = math.NaN()
		h.w.invalidate(root)
	})
	obsNoErrors(t, h)
	if obsBuildCounts[0] != 3 {
		t.Fatalf("NaN prop change builds=%d, want 3", obsBuildCounts[0])
	}
	h.Run(func(*App) { h.w.invalidate(root) })
	obsNoErrors(t, h)
	if obsBuildCounts[0] != 4 {
		t.Fatalf("repeated NaN did not rebuild: builds=%d, want 4", obsBuildCounts[0])
	}
}

type obsValueComp struct {
	ComponentBase
	Observed
	id        string
	src       *Value[int]
	drv       *Derived[int]
	sel       *KeySelector[string]
	counterID int
}

func (c *obsValueComp) Build(cx *Cx) Element {
	bumpObsCount(c.counterID, cx)
	return Text(fmt.Sprintf("%d:%d:%v", c.src.Get(cx), c.drv.Get(cx), c.sel.IsSelected(cx, c.id))).ID(c.id)
}

func TestObservedSkipObservablePointersAndCleanup(t *testing.T) {
	resetObsCounts()
	var v1, v2 Value[int]
	v1.Set(10)
	v2.Set(99)
	drv := Derive(func(at ReadContext) int { return v1.Get(at) * 2 })
	var selected Value[SelectedKey[string]]
	sel := NewKeySelector(&selected)

	activeSrc := &v1
	show := true
	parentTick := 0
	root := newView(func(*Cx) Element {
		d := Div().ID("box").Column().Child(Text(fmt.Sprint(parentTick)).ID("pt"))
		if show {
			d.Child(&obsValueComp{id: "row", src: activeSrc, drv: drv, sel: sel, counterID: 0})
		}
		return d
	})
	h := headless(t, root)
	obsNoErrors(t, h)
	if obsBuildCounts[0] != 1 || presentedNode(h, "box/row").text != "10:20:false" {
		t.Fatalf("initial builds=%d text=%q", obsBuildCounts[0], presentedNode(h, "box/row").text)
	}

	// Owner re-render skips while keeping all subscriptions active.
	h.Run(func(*App) { parentTick = 1; h.w.invalidate(root) })
	obsNoErrors(t, h)
	if obsBuildCounts[0] != 1 {
		t.Fatalf("owner rerender rebuilt: builds=%d", obsBuildCounts[0])
	}

	// Write Value/KeySelector wakes only the Observed component via path.
	h.Run(func(*App) { v1.Set(11) })
	obsNoErrors(t, h)
	if obsBuildCounts[0] != 2 || presentedNode(h, "box/row").text != "11:22:false" {
		t.Fatalf("value write builds=%d text=%q", obsBuildCounts[0], presentedNode(h, "box/row").text)
	}
	h.Run(func(*App) {
		sk, err := NewSelectedKey("row")
		if err != nil {
			t.Fatal(err)
		}
		selected.Set(sk)
	})
	obsNoErrors(t, h)
	if obsBuildCounts[0] != 3 || presentedNode(h, "box/row").text != "11:22:true" {
		t.Fatalf("selector write builds=%d text=%q", obsBuildCounts[0], presentedNode(h, "box/row").text)
	}

	// Rebind src pointer from &v1 to &v2: prop pointer mismatch triggers rebuild.
	h.Run(func(*App) { activeSrc = &v2; h.w.invalidate(root) })
	obsNoErrors(t, h)
	if obsBuildCounts[0] != 4 || presentedNode(h, "box/row").text != "99:22:true" {
		t.Fatalf("pointer rebind builds=%d text=%q", obsBuildCounts[0], presentedNode(h, "box/row").text)
	}

	// Removing component releases skipSlot and all subscriptions cleanly.
	h.Run(func(*App) { show = false; h.w.invalidate(root) })
	obsNoErrors(t, h)
	if len(h.w.skipSlots) != 0 || valueSubscriberCount(&v1.source) != 0 || valueSubscriberCount(&v2.source) != 0 || valueSubscriberCount(&selected.source) != 0 {
		t.Fatalf("after removal leaked: slots=%d v1=%d v2=%d sel=%d",
			len(h.w.skipSlots), valueSubscriberCount(&v1.source), valueSubscriberCount(&v2.source), valueSubscriberCount(&selected.source))
	}
}

type obsFuncComp struct {
	ComponentBase
	Observed
	id        string
	onTap     func(*Cx)
	counterID int
}

func (c *obsFuncComp) Build(cx *Cx) Element {
	bumpObsCount(c.counterID, cx)
	has := c.onTap != nil
	return Text(fmt.Sprintf("%s:%v", c.id, has)).ID(c.id)
}

func TestObservedSkipNilAndNonNilFuncs(t *testing.T) {
	resetObsCounts()
	var fn func(*Cx) = func(*Cx) {}
	root := newView(func(*Cx) Element {
		return Div().ID("root").Child(&obsFuncComp{id: "btn", onTap: fn, counterID: 0})
	})
	h := headless(t, root)
	obsNoErrors(t, h)
	// Initial non-nil func creates NO skipSlot!
	if obsBuildCounts[0] != 1 || len(h.w.skipSlots) != 0 || presentedNode(h, "root/btn").text != "btn:true" {
		t.Fatalf("non-nil func: builds=%d slots=%d", obsBuildCounts[0], len(h.w.skipSlots))
	}
	h.Run(func(*App) { h.w.invalidate(root) })
	obsNoErrors(t, h)
	if obsBuildCounts[0] != 2 || len(h.w.skipSlots) != 0 {
		t.Fatalf("non-nil func still skips or allocates slot: builds=%d slots=%d", obsBuildCounts[0], len(h.w.skipSlots))
	}

	// Clearing func to nil installs skipSlot and subsequent renders skip cleanly.
	h.Run(func(*App) { fn = nil; h.w.invalidate(root) })
	obsNoErrors(t, h)
	if obsBuildCounts[0] != 3 || len(h.w.skipSlots) != 1 || presentedNode(h, "root/btn").text != "btn:false" {
		t.Fatalf("cleared func: builds=%d slots=%d", obsBuildCounts[0], len(h.w.skipSlots))
	}
	h.Run(func(*App) { h.w.invalidate(root) })
	obsNoErrors(t, h)
	if obsBuildCounts[0] != 3 {
		t.Fatalf("nil func did not skip: builds=%d", obsBuildCounts[0])
	}

	// Setting func back to non-nil rebuilds and never skips while non-nil.
	h.Run(func(*App) { fn = func(*Cx) {}; h.w.invalidate(root) })
	obsNoErrors(t, h)
	if obsBuildCounts[0] != 4 || presentedNode(h, "root/btn").text != "btn:true" {
		t.Fatalf("restored non-nil func: builds=%d", obsBuildCounts[0])
	}
	h.Run(func(*App) { h.w.invalidate(root) })
	obsNoErrors(t, h)
	if obsBuildCounts[0] != 5 {
		t.Fatalf("re-enabled non-nil func should not skip: builds=%d", obsBuildCounts[0])
	}
}

type (
	unskippablePtrComp struct {
		ComponentBase
		Observed
		ptr    *int
		src    *Value[int]
		builds *int
	}
	unskippableSliceComp struct {
		ComponentBase
		Observed
		items  []string
		builds *int
	}
	unskippableMapComp struct {
		ComponentBase
		Observed
		dict   map[string]int
		builds *int
	}
	unskippableIfaceComp struct {
		ComponentBase
		Observed
		child  Element
		builds *int
	}
	unskippableChanComp struct {
		ComponentBase
		Observed
		ch     chan int
		builds *int
	}
	unskippableUnsafeComp struct {
		ComponentBase
		Observed
		up     unsafe.Pointer
		builds *int
	}
	unskippableNestedSliceComp struct {
		ComponentBase
		Observed
		wrap   struct{ tags [1][]int }
		builds *int
	}
)

func (c *unskippablePtrComp) Build(cx *Cx) Element {
	if !cx.w.rechecking {
		*c.builds++
	}
	return Text(fmt.Sprintf("ptr:%d:%d", *c.ptr, c.src.Get(cx))).ID("p")
}
func (c *unskippableSliceComp) Build(cx *Cx) Element {
	if !cx.w.rechecking {
		*c.builds++
	}
	return Text(strings.Join(c.items, ",")).ID("s")
}
func (c *unskippableMapComp) Build(cx *Cx) Element {
	if !cx.w.rechecking {
		*c.builds++
	}
	return Text(fmt.Sprint(c.dict["k"])).ID("m")
}
func (c *unskippableIfaceComp) Build(cx *Cx) Element {
	if !cx.w.rechecking {
		*c.builds++
	}
	return Div().ID("i").Child(c.child)
}
func (c *unskippableChanComp) Build(cx *Cx) Element {
	if !cx.w.rechecking {
		*c.builds++
	}
	return Text(fmt.Sprint(c.ch != nil)).ID("c")
}
func (c *unskippableUnsafeComp) Build(cx *Cx) Element {
	if !cx.w.rechecking {
		*c.builds++
	}
	return Text(fmt.Sprint(c.up != nil)).ID("u")
}
func (c *unskippableNestedSliceComp) Build(cx *Cx) Element {
	if !cx.w.rechecking {
		*c.builds++
	}
	return Text(fmt.Sprint(len(c.wrap.tags[0]))).ID("n")
}

func TestObservedSkipUnskippableFieldsCreateZeroSlots(t *testing.T) {
	num := 1
	var v Value[int]
	ch := make(chan int)
	var b1, b2, b3, b4, b5, b6, b7 int
	ptr := &unskippablePtrComp{ptr: &num, src: &v, builds: &b1}
	slc := &unskippableSliceComp{items: []string{"a"}, builds: &b2}
	mp := &unskippableMapComp{dict: map[string]int{"k": 1}, builds: &b3}
	ifc := &unskippableIfaceComp{child: Text("in").ID("ic"), builds: &b4}
	chn := &unskippableChanComp{ch: ch, builds: &b5}
	uns := &unskippableUnsafeComp{up: unsafe.Pointer(&num), builds: &b6}
	nst := &unskippableNestedSliceComp{wrap: struct{ tags [1][]int }{tags: [1][]int{{1, 2}}}, builds: &b7}

	root := newView(func(*Cx) Element {
		return Div().ID("root").Column().Child(ptr, slc, mp, ifc, chn, uns, nst)
	})
	h := headless(t, root)
	obsNoErrors(t, h)
	if len(h.w.skipSlots) != 0 {
		t.Fatalf("unskippable fields created %d skipSlots, want 0", len(h.w.skipSlots))
	}

	// Mutating fields in place + parent re-render rebuilds all of them (stage 2 fallback).
	h.Run(func(*App) {
		num = 2
		slc.items[0] = "b"
		mp.dict["k"] = 9
		h.w.invalidate(root)
	})
	obsNoErrors(t, h)
	if b1 != 2 || b2 != 2 || b3 != 2 || b4 != 2 || b5 != 2 || b6 != 2 || b7 != 2 || len(h.w.skipSlots) != 0 {
		t.Fatalf("builds=(%d,%d,%d,%d,%d,%d,%d) slots=%d", b1, b2, b3, b4, b5, b6, b7, len(h.w.skipSlots))
	}
	if presentedNode(h, "root/p").text != "ptr:2:0" || presentedNode(h, "root/s").text != "b" || presentedNode(h, "root/m").text != "9" {
		t.Fatalf("unexpected texts after rebuild")
	}

	// Value reads inside an unskippable Observed component still build a stage 2 component boundary!
	h.Run(func(*App) { v.Set(5) })
	obsNoErrors(t, h)
	if b1 != 3 || presentedNode(h, "root/p").text != "ptr:2:5" {
		t.Fatalf("stage 2 boundary failed: b1=%d text=%q", b1, presentedNode(h, "root/p").text)
	}
}

type plainUnobservedComp struct {
	ComponentBase
	label     string
	counterID int
}

func (c *plainUnobservedComp) Build(cx *Cx) Element {
	bumpObsCount(c.counterID, cx)
	return Text(c.label).ID("plain")
}

type nonPtrObservedComp struct {
	Observed
	label     string
	counterID int
}

func (nonPtrObservedComp) isElement() {}
func (nonPtrObservedComp) component() {}

func (c nonPtrObservedComp) Build(cx *Cx) Element {
	bumpObsCount(c.counterID, cx)
	return Text(c.label).ID("val")
}

func TestObservedSkipPlainAndNonPointerUnchanged(t *testing.T) {
	resetObsCounts()
	root := newView(func(*Cx) Element {
		return Div().ID("r").Column().Child(
			&plainUnobservedComp{label: "p", counterID: 0},
			nonPtrObservedComp{label: "v", counterID: 1},
		)
	})
	h := headless(t, root)
	obsNoErrors(t, h)
	h.Run(func(*App) { h.w.invalidate(root) })
	obsNoErrors(t, h)
	if obsBuildCounts[0] != 2 || obsBuildCounts[1] != 2 || len(h.w.skipSlots) != 0 {
		t.Fatalf("unexpected skip or slot: pb=%d vb=%d slots=%d", obsBuildCounts[0], obsBuildCounts[1], len(h.w.skipSlots))
	}
}

type obsConditionalNilComp struct {
	ComponentBase
	Observed
	id        string
	show      bool
	counterID int
}

func (c *obsConditionalNilComp) Build(cx *Cx) Element {
	bumpObsCount(c.counterID, cx)
	if !c.show {
		return nil
	}
	return Text(c.id).ID(c.id)
}

type obsNestedOuterComp struct {
	ComponentBase
	Observed
	id        string
	inner     *Value[string]
	counterID int
	innerCID  int
}

type obsNestedInnerComp struct {
	ComponentBase
	Observed
	id        string
	val       *Value[string]
	counterID int
}

func (c *obsNestedInnerComp) Build(cx *Cx) Element {
	bumpObsCount(c.counterID, cx)
	return Text(c.val.Get(cx)).ID(c.id)
}

func (c *obsNestedOuterComp) Build(cx *Cx) Element {
	bumpObsCount(c.counterID, cx)
	return Div().ID(c.id).Child(&obsNestedInnerComp{id: "leaf", val: c.inner, counterID: c.innerCID})
}

type obsRecursiveComp struct {
	ComponentBase
	Observed
	depth int
}

func (c *obsRecursiveComp) Build(*Cx) Element {
	return &obsRecursiveComp{depth: c.depth + 1}
}

func TestObservedSkipNilSiblingsNestedAndDepthLimit(t *testing.T) {
	resetObsCounts()
	showFirst := false
	insertLead := false
	root := newView(func(*Cx) Element {
		col := Div().ID("box").Column()
		if insertLead {
			col.Child(&obsConditionalNilComp{id: "lead", show: true, counterID: 2})
		}
		col.Child(
			&obsConditionalNilComp{id: "c1", show: showFirst, counterID: 0},
			&obsConditionalNilComp{id: "c2", show: true, counterID: 1},
		)
		return col
	})
	h := headless(t, root)
	obsNoErrors(t, h)
	if obsBuildCounts[0] != 1 || obsBuildCounts[1] != 1 || len(h.w.skipSlots) != 2 {
		t.Fatalf("initial (%d,%d) slots=%d", obsBuildCounts[0], obsBuildCounts[1], len(h.w.skipSlots))
	}
	h.Run(func(*App) { h.w.invalidate(root) })
	obsNoErrors(t, h)
	if obsBuildCounts[0] != 1 || obsBuildCounts[1] != 1 {
		t.Fatalf("nil sibling did not skip: (%d,%d)", obsBuildCounts[0], obsBuildCounts[1])
	}

	// Inserting a leading sibling shifts indices -> downstream slots rebuild cleanly with updated props.
	h.Run(func(*App) { insertLead = true; h.w.invalidate(root) })
	obsNoErrors(t, h)
	if len(h.w.skipSlots) != 3 || presentedNode(h, "box/lead").text != "lead" || presentedNode(h, "box/c2").text != "c2" {
		t.Fatalf("after insert slots=%d", len(h.w.skipSlots))
	}
	// Removing leading sibling retires extra trailing slot at commit.
	h.Run(func(*App) { insertLead = false; h.w.invalidate(root) })
	obsNoErrors(t, h)
	if len(h.w.skipSlots) != 2 || presentedNode(h, "box/c2").text != "c2" {
		t.Fatalf("after remove slots=%d", len(h.w.skipSlots))
	}

	// Nested Observed inside Observed: inner Value rebuilds only inner.
	var inner Value[string]
	inner.Set("v0")
	nRoot := newView(func(*Cx) Element {
		return &obsNestedOuterComp{id: "top", inner: &inner, counterID: 5, innerCID: 6}
	})
	hn := headless(t, nRoot)
	obsNoErrors(t, hn)
	hn.Run(func(*App) { inner.Set("v1") })
	obsNoErrors(t, hn)
	if obsBuildCounts[5] != 1 || obsBuildCounts[6] != 2 || presentedNode(hn, "top/leaf").text != "v1" {
		t.Fatalf("nested inner value rebuild ob=%d ib=%d", obsBuildCounts[5], obsBuildCounts[6])
	}
	hn.Run(func(*App) { hn.w.invalidate(nRoot) })
	obsNoErrors(t, hn)
	if obsBuildCounts[5] != 1 || obsBuildCounts[6] != 2 {
		t.Fatalf("owner rerender after path rebuild rebuilt ob=%d ib=%d", obsBuildCounts[5], obsBuildCounts[6])
	}

	// Recursive Observed component stops safely at maxComponentDepth.
	rView := newView(func(*Cx) Element { return &obsRecursiveComp{} })
	hr := NewHeadless(rView, HeadlessOptions{})
	defer hr.Close()
	if errs := hr.Errors(); len(errs) == 0 || !strings.Contains(errs[0].Error(), "recursive Build") {
		t.Fatalf("recursive Observed error = %v", errs)
	}
}

type obsEnvKind uint8

const (
	obsEnvSize obsEnvKind = iota
	obsEnvScale
	obsEnvDir
	obsEnvTheme
	obsEnvMotion
	obsEnvTitleBar
	obsEnvCalendar
	obsEnvRadio
)

type obsEnvComp struct {
	ComponentBase
	Observed
	kind      obsEnvKind
	counterID int
}

func (c *obsEnvComp) Build(cx *Cx) Element {
	bumpObsCount(c.counterID, cx)
	switch c.kind {
	case obsEnvSize:
		s := cx.WindowSize()
		return Text(fmt.Sprintf("%v:%v", s.Width, s.Height)).ID("size")
	case obsEnvScale:
		sz := cx.MeasureText("hello", TextStyle{Size: 14})
		return Text(fmt.Sprintf("%.1f", sz.Width)).ID("scale")
	case obsEnvDir:
		return Text(fmt.Sprint(cx.LayoutDirection())).ID("dir")
	case obsEnvTheme:
		return Text(fmt.Sprintf("%v", cx.Theme().Accent)).ID("theme")
	case obsEnvMotion:
		return Text(fmt.Sprintf("motion:%v", cx.ReducedMotion())).ID("motion")
	case obsEnvTitleBar:
		return Text(fmt.Sprintf("%v", cx.TitleBarArea().Height)).ID("tb")
	case obsEnvCalendar:
		return Calendar("cal", Date{})
	default:
		return Radio("a", "a").Text("A")
	}
}

func TestObservedSkipEnvironmentDependenciesAndReplay(t *testing.T) {
	resetObsCounts()
	day1 := time.Date(2026, 11, 29, 10, 0, 0, 0, time.UTC)
	day2 := day1.Add(24 * time.Hour)
	radioVal := "a"

	root := newView(func(*Cx) Element {
		return Div().ID("env").Column().Child(
			&obsEnvComp{kind: obsEnvSize, counterID: 0},
			&obsEnvComp{kind: obsEnvScale, counterID: 1},
			&obsEnvComp{kind: obsEnvDir, counterID: 2},
			&obsEnvComp{kind: obsEnvTheme, counterID: 3},
			&obsEnvComp{kind: obsEnvMotion, counterID: 4},
			&obsEnvComp{kind: obsEnvTitleBar, counterID: 5},
			&obsEnvComp{kind: obsEnvCalendar, counterID: 6},
			RadioGroup("rg", radioVal).OnSelect(func(_ *Cx, v string) { radioVal = v }).Child(
				&obsEnvComp{kind: obsEnvRadio, counterID: 7},
			),
		)
	})
	h := NewHeadless(root, HeadlessOptions{Width: 400, Height: 300, ManualClock: true})
	defer h.Close()
	obsNoErrors(t, h)
	h.Run(func(a *App) {
		c := day1
		a.clock = &c
		a.refreshCalendarZone()
	})
	obsNoErrors(t, h)

	h.Run(func(*App) { h.w.invalidate(root) })
	obsNoErrors(t, h)
	if obsBuildCounts[0] != 1 || obsBuildCounts[1] != 1 || obsBuildCounts[2] != 1 || obsBuildCounts[3] != 1 ||
		obsBuildCounts[4] != 1 || obsBuildCounts[5] != 1 || obsBuildCounts[6] != 1 {
		t.Fatalf("plain rerender rebuilt: counts=%v", obsBuildCounts[:7])
	}
	deps := h.w.views[root].windowDeps
	if deps&viewDepWindowSize == 0 || deps&viewDepWindowScale == 0 || deps&viewDepTitleBarArea == 0 {
		t.Fatalf("view dep replay missing")
	}
	h.Run(func(a *App) {
		c := day2
		a.clock = &c
		a.refreshCalendarZone()
	})
	obsNoErrors(t, h)
	if h.w.calendar == nil || h.w.calendar.live.day != DateFromTime(day2) {
		t.Fatalf("calendar day failed to update")
	}

	h.Resize(640, 480, 1)
	obsNoErrors(t, h)
	if obsBuildCounts[0] != 2 || obsBuildCounts[3] != 1 || obsBuildCounts[2] != 1 {
		t.Fatalf("resize builds: size=%d theme=%d dir=%d", obsBuildCounts[0], obsBuildCounts[3], obsBuildCounts[2])
	}
	h.Resize(640, 480, 2)
	obsNoErrors(t, h)
	if obsBuildCounts[1] != 2 {
		t.Fatalf("scaleB=%d, want 2", obsBuildCounts[1])
	}
	h.Run(func(a *App) { a.SetTheme(DarkTheme()) })
	obsNoErrors(t, h)
	if obsBuildCounts[3] != 2 || obsBuildCounts[4] != 2 {
		t.Fatalf("SetTheme: theme=%d motion=%d", obsBuildCounts[3], obsBuildCounts[4])
	}
	h.Run(func(a *App) { a.SetLang("ja") })
	obsNoErrors(t, h)
	if obsBuildCounts[3] != 3 || obsBuildCounts[4] != 3 {
		t.Fatalf("SetLang: theme=%d motion=%d", obsBuildCounts[3], obsBuildCounts[4])
	}
	themeBefore, dirBefore, sizeBefore := obsBuildCounts[3], obsBuildCounts[2], obsBuildCounts[0]
	h.Run(func(a *App) { a.SetReducedMotionOverride(true) })
	obsNoErrors(t, h)
	h.Run(func(a *App) { a.SetReducedMotionOverride(false) })
	obsNoErrors(t, h)
	if obsBuildCounts[4] != 5 {
		t.Fatalf("SetReducedMotionOverride motion=%d, want 5", obsBuildCounts[4])
	}
	if obsBuildCounts[3] != themeBefore || obsBuildCounts[2] != dirBefore || obsBuildCounts[0] != sizeBefore {
		t.Fatalf("unsubscribed Memos rebuilt on ReducedMotion change: theme=%d->%d dir=%d->%d size=%d->%d",
			themeBefore, obsBuildCounts[3], dirBefore, obsBuildCounts[2], sizeBefore, obsBuildCounts[0])
	}
	h.Run(func(*App) { h.Window().SetLayoutDirection(LayoutDirectionRightToLeft) })
	obsNoErrors(t, h)
	if obsBuildCounts[2] < 2 {
		t.Fatalf("SetLayoutDirection dir=%d", obsBuildCounts[2])
	}

	if n := h.Find("env/rg/a"); n == nil || n.Checked == nil || !*n.Checked {
		t.Fatalf("radio a should initially be selected")
	}
	h.Run(func(*App) { radioVal = "b"; h.w.invalidate(root) })
	obsNoErrors(t, h)
	if n := h.Find("env/rg/a"); n == nil || n.Checked == nil || *n.Checked {
		t.Fatalf("radio a stayed selected after outer RadioGroup changed to b")
	}
}

type obsKeyedObsState struct {
	val  Value[int]
	drv  *Derived[int]
	anim Animated[float32]
}

type obsKeyedObsComp struct {
	ComponentBase
	Observed
	id        string
	counterID int
}

func (c *obsKeyedObsComp) Build(cx *Cx) Element {
	bumpObsCount(c.counterID, cx)
	st := KeyedState[obsKeyedObsState](cx, "obs")
	if st.drv == nil && !cx.w.rechecking {
		st.val.Set(7)
		st.drv = Derive(func(at ReadContext) int { return st.val.Get(at) + 3 })
	}
	v := 7
	d := 10
	if st.drv != nil {
		v = st.val.Get(cx)
		d = st.drv.Get(cx)
	}
	return Text(fmt.Sprintf("%d:%d", v, d)).ID(c.id)
}

type obsMutablePlainState struct{ n int }

type plainChildMutableKeyed struct {
	id string
}

func (plainChildMutableKeyed) isElement() {}
func (plainChildMutableKeyed) component() {}
func (p plainChildMutableKeyed) Build(cx *Cx) Element {
	st := KeyedState[obsMutablePlainState](cx, "mut")
	return Text(fmt.Sprint(st.n)).ID(p.id)
}

type obsOuterKeyedAuditComp struct {
	ComponentBase
	Observed
	useDirect bool
	useChild  bool
	counterID int
}

func (c *obsOuterKeyedAuditComp) Build(cx *Cx) Element {
	bumpObsCount(c.counterID, cx)
	if c.useChild {
		return Div().ID("audit").Child(plainChildMutableKeyed{id: "child"})
	}
	if c.useDirect {
		st := KeyedState[obsMutablePlainState](cx, "mut")
		return Text(fmt.Sprint(st.n)).ID("audit")
	}
	return Text("clean").ID("audit")
}

var obsEmbedViews [4]View

type obsEmbedComp struct {
	ComponentBase
	Observed
	viewID    int
	counterID int
}

func (c *obsEmbedComp) Build(cx *Cx) Element {
	bumpObsCount(c.counterID, cx)
	return Div().ID("holder").Child(Embed(obsEmbedViews[c.viewID]))
}

func TestObservedSkipKeyedStateObservableAndMutableAudit(t *testing.T) {
	resetObsCounts()
	// 1. Observable KeyedState types allow skipping and clean up on removal.
	show := true
	okRoot := newView(func(*Cx) Element {
		d := Div().ID("wrap")
		if show {
			d.Child(&obsKeyedObsComp{id: "ok", counterID: 0})
		}
		return d
	})
	h := headless(t, okRoot)
	obsNoErrors(t, h)
	if obsBuildCounts[0] != 1 || presentedNode(h, "wrap/ok").text != "7:10" {
		t.Fatalf("initial okB=%d", obsBuildCounts[0])
	}
	h.Run(func(*App) { h.w.invalidate(okRoot) })
	obsNoErrors(t, h)
	if obsBuildCounts[0] != 1 {
		t.Fatalf("observable KeyedState prevented skip: okB=%d", obsBuildCounts[0])
	}
	h.Run(func(*App) { show = false; h.w.invalidate(okRoot) })
	obsNoErrors(t, h)
	if len(h.w.skipSlots) != 0 || len(h.w.keyed) != 0 {
		t.Fatalf("observable KeyedState leaked: slots=%d keyed=%d", len(h.w.skipSlots), len(h.w.keyed))
	}

	// 2. Mutable plain KeyedState (direct or bubbled from non-Observed child) blocks skipping!
	useDirect, useChild := true, false
	aRoot := newView(func(*Cx) Element {
		return &obsOuterKeyedAuditComp{useDirect: useDirect, useChild: useChild, counterID: 1}
	})
	ha := headless(t, aRoot)
	obsNoErrors(t, ha)
	if obsBuildCounts[1] != 1 {
		t.Fatalf("initial ab=%d", obsBuildCounts[1])
	}
	ha.Run(func(*App) { ha.w.invalidate(aRoot) })
	obsNoErrors(t, ha)
	if obsBuildCounts[1] != 2 {
		t.Fatalf("direct plain KeyedState should block skipping: ab=%d", obsBuildCounts[1])
	}
	// Bubbled from plain child inside Observed component also blocks skipping!
	ha.Run(func(*App) { useDirect = false; useChild = true; ha.w.invalidate(aRoot) })
	obsNoErrors(t, ha)
	if obsBuildCounts[1] != 3 {
		t.Fatalf("ab=%d, want 3", obsBuildCounts[1])
	}
	ha.Run(func(*App) { ha.w.invalidate(aRoot) })
	obsNoErrors(t, ha)
	if obsBuildCounts[1] != 4 {
		t.Fatalf("bubbled plain KeyedState should block skipping: ab=%d", obsBuildCounts[1])
	}
	// Once plain KeyedState is no longer requested, skipping resumes!
	ha.Run(func(*App) { useChild = false; ha.w.invalidate(aRoot) })
	obsNoErrors(t, ha)
	if obsBuildCounts[1] != 5 {
		t.Fatalf("ab=%d, want 5", obsBuildCounts[1])
	}
	ha.Run(func(*App) { ha.w.invalidate(aRoot) })
	obsNoErrors(t, ha)
	if obsBuildCounts[1] != 5 {
		t.Fatalf("did not resume skipping after dropping plain KeyedState: ab=%d", obsBuildCounts[1])
	}

	// 3. Embedded child View's own plain KeyedState does NOT disqualify parent Observed component!
	obsEmbedViews[0] = newView(func(cx *Cx) Element {
		st := KeyedState[obsMutablePlainState](cx, "cv")
		return Text(fmt.Sprint(st.n)).ID("cvtext")
	})
	defer func() { obsEmbedViews[0] = nil }()
	vRoot := newView(func(*Cx) Element {
		return &obsEmbedComp{viewID: 0, counterID: 2}
	})
	hv := headless(t, vRoot)
	obsNoErrors(t, hv)
	hv.Run(func(*App) { hv.w.invalidate(vRoot) })
	obsNoErrors(t, hv)
	if obsBuildCounts[2] != 1 {
		t.Fatalf("child view KeyedState leaked into outer Observed skip audit: vb=%d", obsBuildCounts[2])
	}
}

func TestObservedSkipFrameFailureRollback(t *testing.T) {
	resetObsCounts()
	failFrame := false
	label := "k1"
	root := newView(func(*Cx) Element {
		col := Div().ID("r").Column().Child(&obsMutableInPlaceComp{label: label, score: 1, counterID: 0})
		if failFrame {
			col.Child(Div().ID("dup"), Div().ID("dup"))
		}
		return col
	})
	h := headless(t, root)
	obsNoErrors(t, h)
	if obsBuildCounts[0] != 1 || presentedNode(h, "r/card").text != "k1:1.0" {
		t.Fatalf("initial builds=%d", obsBuildCounts[0])
	}
	h.Run(func(*App) { label = "k2"; failFrame = true; h.w.invalidate(root) })
	if len(h.Errors()) == 0 {
		t.Fatal("expected frame error")
	}
	if presentedNode(h, "r/card").text != "k1:1.0" {
		t.Fatalf("rolled back text corrupted: %q", presentedNode(h, "r/card").text)
	}
	beforeErrs := len(h.Errors())
	h.Run(func(*App) { failFrame = false; h.w.invalidate(root) })
	obsNoNewErrors(t, h, beforeErrs)
	if obsBuildCounts[0] != 3 || presentedNode(h, "r/card").text != "k2:1.0" {
		t.Fatalf("after recovery builds=%d text=%q, want builds=3 text=k2:1.0", obsBuildCounts[0], presentedNode(h, "r/card").text)
	}
}

var obsTestSecret = "v1"

type obsLeakyComp struct {
	ComponentBase
	Observed
	tag string
}

func (c *obsLeakyComp) Build(*Cx) Element {
	return Text(obsTestSecret).ID(c.tag)
}

type obsFieldComp struct {
	ComponentBase
	Observed
	src *Value[string]
	val string
}

func (c *obsFieldComp) Build(cx *Cx) Element {
	v := c.val
	return Div().ID("fc").Column().Child(
		Text(c.src.Get(cx)).ID("fv"),
		Field("Name", TextField("in", v).OnChange(func(_ *Cx, s string) { v = s })),
	)
}

func TestObservedSkipVerifyDetectsStaleAndAllowsField(t *testing.T) {
	obsTestSecret = "v1"
	for _, opts := range []struct {
		name string
		opts HeadlessOptions
	}{
		{"incremental", HeadlessOptions{verifyIncremental: true}},
		{"notify", HeadlessOptions{verifyNotify: true}},
	} {
		t.Run(opts.name, func(t *testing.T) {
			obsTestSecret = "v1"
			root := newView(func(*Cx) Element {
				return Div().Child(&obsLeakyComp{tag: "t"})
			})
			h := NewHeadless(root, opts.opts)
			defer h.Close()
			obsNoErrors(t, h)

			h.Run(func(*App) { obsTestSecret = "v2"; h.w.invalidate(root) })
			if len(h.Errors()) == 0 {
				t.Fatalf("%s failed to detect stale Observed skip", opts.name)
			}
		})
	}

	var text Value[string]
	text.Set("hello")
	fRoot := newView(func(*Cx) Element {
		return Div().ID("froot").Child(&obsFieldComp{src: &text, val: "world"})
	})
	hf := NewHeadless(fRoot, HeadlessOptions{verifyIncremental: true, verifyNotify: true})
	defer hf.Close()
	obsNoErrors(t, hf)
	hf.Run(func(*App) { hf.w.invalidate(fRoot) })
	obsNoErrors(t, hf)

	hf.Run(func(*App) { hf.w.closeRuntime() })
	if len(hf.w.skipSlots) != 0 || valueSubscriberCount(&text.source) != 0 {
		t.Fatalf("close leaked: slots=%d subs=%d", len(hf.w.skipSlots), valueSubscriberCount(&text.source))
	}
}

func TestObservedSkipOverlayDegradesCleanly(t *testing.T) {
	resetObsCounts()
	root := newView(func(*Cx) Element {
		return Div().ID("main").Child(Anchored(Div().ID("pop").Child(
			&obsMutableInPlaceComp{label: "ov", score: 2, counterID: 0},
		)))
	})
	h := headless(t, root)
	obsNoErrors(t, h)
	if obsBuildCounts[0] != 1 || presentedNode(h, "main/pop/card").text != "ov:2.0" {
		t.Fatalf("overlay builds=%d", obsBuildCounts[0])
	}
	h.Run(func(*App) { h.w.invalidate(root) })
	obsNoErrors(t, h)
	if len(h.w.skipSlots) != 0 || obsBuildCounts[0] != 2 {
		t.Fatalf("overlay should degrade without skipSlots: slots=%d builds=%d", len(h.w.skipSlots), obsBuildCounts[0])
	}
}

type obsRandomRowComp struct {
	ComponentBase
	Observed
	idx   int
	prop  int
	src   *Value[int]
	onTap func(*Cx)
}

func (c *obsRandomRowComp) Build(cx *Cx) Element {
	v := c.src.Get(cx)
	hasTap := c.onTap != nil
	return Text(fmt.Sprintf("%d:%d:%d:%v", c.idx, c.prop, v, hasTap)).ID(fmt.Sprintf("r%d", c.idx))
}

func TestObservedSkipRandomChanges(t *testing.T) {
	for _, seed := range []int64{1, 7, 42} {
		t.Run(fmt.Sprint(seed), func(t *testing.T) {
			rng := rand.New(rand.NewSource(seed))
			type rowState struct {
				prop   int
				local  Value[int]
				alive  bool
				hasTap bool
			}
			rows := make([]rowState, 12)
			for i := range rows {
				rows[i].prop = i
				rows[i].alive = i < 8
			}
			tap := func(*Cx) {}
			var root *viewFunc
			root = newView(func(*Cx) Element {
				col := Div().ID("list").Column()
				for i := range rows {
					if !rows[i].alive {
						continue
					}
					var fn func(*Cx)
					if rows[i].hasTap {
						fn = tap
					}
					col.Child(&obsRandomRowComp{
						idx:   i,
						prop:  rows[i].prop,
						src:   &rows[i].local,
						onTap: fn,
					})
				}
				return col
			})
			h := headless(t, root)
			obsNoErrors(t, h)

			checkOracle := func() {
				t.Helper()
				for i := range rows {
					n := h.w.presented.byID.get(fmt.Sprintf("list/r%d", i))
					if !rows[i].alive {
						if n != nil {
							t.Fatalf("seed %d: dead row %d still presented", seed, i)
						}
						continue
					}
					want := fmt.Sprintf("%d:%d:%d:%v", i, rows[i].prop, rows[i].local.value, rows[i].hasTap)
					if n == nil || n.text != want {
						t.Fatalf("seed %d: row %d got %v, want %q", seed, i, n, want)
					}
				}
			}

			for step := range 120 {
				h.Run(func(*App) {
					switch rng.Intn(5) {
					case 0:
						idx := rng.Intn(len(rows))
						rows[idx].prop += rng.Intn(3) + 1
						h.w.invalidate(root)
					case 1:
						idx := rng.Intn(len(rows))
						rows[idx].local.Set(step + 1)
					case 2:
						idx := rng.Intn(len(rows))
						rows[idx].alive = !rows[idx].alive
						h.w.invalidate(root)
					case 3:
						idx := rng.Intn(len(rows))
						rows[idx].hasTap = !rows[idx].hasTap
						h.w.invalidate(root)
					case 4:
						h.w.invalidate(root)
					}
				})
				obsNoErrors(t, h)
				checkOracle()
			}

			h.Run(func(*App) {
				for i := range rows {
					rows[i].alive = false
				}
				h.w.invalidate(root)
			})
			obsNoErrors(t, h)
			if len(h.w.skipSlots) != 0 {
				t.Fatalf("seed %d: skipSlots=%d after clearing all rows", seed, len(h.w.skipSlots))
			}
			for i := range rows {
				if subs := valueSubscriberCount(&rows[i].local.source); subs != 0 {
					t.Fatalf("seed %d: row %d retained %d subscribers", seed, i, subs)
				}
			}
		})
	}
}

type obsNestedKeyedOuterComp struct {
	ComponentBase
	Observed
	useMut    bool
	counterID int
}

func (c *obsNestedKeyedOuterComp) Build(cx *Cx) Element {
	bumpObsCount(c.counterID, cx)
	return Div().ID("outer").Child(&obsOuterKeyedAuditComp{
		useDirect: c.useMut,
		counterID: c.counterID + 1,
	})
}

func TestObservedSkipNestedObservedKeyedStateBubbling(t *testing.T) {
	resetObsCounts()
	useMut := true
	root := newView(func(*Cx) Element {
		return &obsNestedKeyedOuterComp{useMut: useMut, counterID: 0}
	})
	h := headless(t, root)
	obsNoErrors(t, h)
	if obsBuildCounts[0] != 1 || obsBuildCounts[1] != 1 {
		t.Fatalf("initial builds=%d/%d", obsBuildCounts[0], obsBuildCounts[1])
	}
	h.Run(func(*App) { h.w.invalidate(root) })
	obsNoErrors(t, h)
	if obsBuildCounts[0] != 2 || obsBuildCounts[1] != 2 {
		t.Fatalf("nested Observed mutable KeyedState should block both outer and inner: got %d/%d", obsBuildCounts[0], obsBuildCounts[1])
	}
	h.Run(func(*App) { useMut = false; h.w.invalidate(root) })
	obsNoErrors(t, h)
	if obsBuildCounts[0] != 3 || obsBuildCounts[1] != 3 {
		t.Fatalf("after dropping mutable KeyedState builds=%d/%d, want 3/3", obsBuildCounts[0], obsBuildCounts[1])
	}
	h.Run(func(*App) { h.w.invalidate(root) })
	obsNoErrors(t, h)
	if obsBuildCounts[0] != 3 || obsBuildCounts[1] != 3 {
		t.Fatalf("did not resume skipping across nested Observed components: got %d/%d", obsBuildCounts[0], obsBuildCounts[1])
	}
}

type plainWindowSizeChild struct {
	id string
}

func (plainWindowSizeChild) isElement() {}
func (plainWindowSizeChild) component() {}
func (c plainWindowSizeChild) Build(cx *Cx) Element {
	sz := cx.WindowSize()
	return Text(fmt.Sprintf("%d", int(sz.Width))).ID(c.id)
}

type obsWindowChildHost struct {
	ComponentBase
	Observed
	counterID int
}

func (c *obsWindowChildHost) Build(cx *Cx) Element {
	bumpObsCount(c.counterID, cx)
	return Div().ID("host").Child(plainWindowSizeChild{id: "ws"})
}

func TestObservedSkipNonBoundaryChildWindowSizeEnv(t *testing.T) {
	resetObsCounts()
	root := newView(func(*Cx) Element {
		return &obsWindowChildHost{counterID: 0}
	})
	h := NewHeadless(root, HeadlessOptions{Width: 400, Height: 300, verifyIncremental: true})
	defer h.Close()
	obsNoErrors(t, h)
	if obsBuildCounts[0] != 1 {
		t.Fatalf("initial builds=%d", obsBuildCounts[0])
	}
	h.Run(func(*App) { h.w.invalidate(root) })
	obsNoErrors(t, h)
	if obsBuildCounts[0] != 1 {
		t.Fatalf("did not skip with matching WindowSize: builds=%d", obsBuildCounts[0])
	}
	h.Resize(640, 480, 1)
	obsNoErrors(t, h)
	if obsBuildCounts[0] < 2 {
		t.Fatalf("WindowSize change in non-boundary child did not rebuild Observed host: builds=%d", obsBuildCounts[0])
	}
	if got := presentedNode(h, "host/ws").text; got != "640" {
		t.Fatalf("ws=%q, want 640", got)
	}
}

type plainPathKeyedChild struct {
	id  string
	src *Value[bool]
}

func (*plainPathKeyedChild) isElement() {}
func (*plainPathKeyedChild) component() {}
func (c *plainPathKeyedChild) Build(cx *Cx) Element {
	if c.src.Get(cx) {
		st := KeyedState[obsMutablePlainState](cx, "late")
		return Text(fmt.Sprintf("mut:%d", st.n)).ID(c.id)
	}
	return Text("clean").ID(c.id)
}

type obsPathHostComp struct {
	ComponentBase
	Observed
	src       *Value[bool]
	counterID int
}

func (c *obsPathHostComp) Build(cx *Cx) Element {
	bumpObsCount(c.counterID, cx)
	return Div().ID("pathhost").Child(&plainPathKeyedChild{id: "inner", src: c.src})
}

func TestObservedSkipPathRebuildBubblesMutableKeyedState(t *testing.T) {
	resetObsCounts()
	src := new(Value[bool])
	root := newView(func(*Cx) Element {
		return &obsPathHostComp{src: src, counterID: 0}
	})
	h := headless(t, root)
	obsNoErrors(t, h)
	if obsBuildCounts[0] != 1 || presentedNode(h, "pathhost/inner").text != "clean" {
		t.Fatalf("initial builds=%d text=%q", obsBuildCounts[0], presentedNode(h, "pathhost/inner").text)
	}
	h.Run(func(*App) { h.w.invalidate(root) })
	obsNoErrors(t, h)
	if obsBuildCounts[0] != 1 {
		t.Fatalf("host did not skip when path child was clean: builds=%d", obsBuildCounts[0])
	}
	// Mutating src rebuilds plainPathKeyedChild via pathSteps inside obsPathHostComp's
	// cached subtree and introduces mutable KeyedState without invalidating root.
	h.Run(func(*App) { src.Set(true) })
	obsNoErrors(t, h)
	if obsBuildCounts[0] != 1 || presentedNode(h, "pathhost/inner").text != "mut:0" {
		t.Fatalf("path update builds=%d text=%q, want 1 / mut:0", obsBuildCounts[0], presentedNode(h, "pathhost/inner").text)
	}
	// On subsequent owner Render, bubbled mutable KeyedState from rebuildPath must block skipping.
	h.Run(func(*App) { h.w.invalidate(root) })
	obsNoErrors(t, h)
	if obsBuildCounts[0] != 2 {
		t.Fatalf("rebuildPath mutable KeyedState failed to block next owner skip: builds=%d", obsBuildCounts[0])
	}
}
