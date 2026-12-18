package ui

import (
	"fmt"
	"math/rand"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"
	"unsafe"
	"weak"
)

func presentedNode(h *Headless, id string) *node {
	var n *node
	h.do(func() { n = h.w.presented.byID.get(id) })
	return n
}

// A re-rendered view shares the subtrees of unchanged Divs with IDs, nested
// ones included, and builds only what changed.
func TestIncrementalMemoReusesUnchangedElements(t *testing.T) {
	header, texts, widths, extra := "a", []string{"one", "two", "three"}, []float32{100, 100, 100}, false
	root := newView(func(cx *Cx) Element {
		list := Div().ID("list").Column()
		for i, s := range texts {
			row := Div().ID(fmt.Sprint("row", i)).Width(widths[i]).Child(Text(s).ID("text"), Div().ID("inner").Child(Icon(IconCheck)))
			if i == 0 && extra {
				row.Child(Text("extra"))
			}
			list.Child(row)
		}
		return Div().ID("root").Column().Child(Text(header).ID("header"), list)
	})
	h := NewHeadless(root, HeadlessOptions{Width: 400, Height: 300, verifyIncremental: true})
	defer h.Close()
	noErrors(t, h)
	ids := []string{"root/list", "root/list/row0", "root/list/row1", "root/list/row2", "root/list/row0/inner"}
	snapshot := func() map[string]*node {
		s := make(map[string]*node, len(ids))
		for _, id := range ids {
			s[id] = presentedNode(h, id)
		}
		return s
	}
	step := func(name string, change func(), rebuilt ...string) {
		t.Helper()
		before := snapshot()
		var reused int
		h.do(func() { reused = h.w.reusedElems })
		update(h, root, change)
		noErrors(t, h)
		after := snapshot()
		for _, id := range ids {
			want := !slices.Contains(rebuilt, id)
			if got := after[id] == before[id]; got != want {
				t.Errorf("%s: %s shared = %v, want %v", name, id, got, want)
			}
		}
		h.do(func() {
			if h.w.reusedElems == reused {
				t.Errorf("%s: no element memo was reused", name)
			}
		})
	}
	step("header", func() { header = "b" })
	if n := presentedNode(h, "root/header"); n.text != "b" {
		t.Fatalf("header = %q", n.text)
	}
	step("text", func() { texts[1] = "TWO" }, "root/list", "root/list/row1")
	if n := presentedNode(h, "root/list/row1/text"); n.text != "TWO" {
		t.Fatalf("row 1 text = %q", n.text)
	}
	step("style", func() { widths[2] = 150 }, "root/list", "root/list/row2")
	if n := presentedNode(h, "root/list/row2"); n.bounds.Width != 150 {
		t.Fatalf("row 2 width = %v", n.bounds.Width)
	}
	step("children", func() { extra = true }, "root/list", "root/list/row0")
	if n := presentedNode(h, "root/list/row0"); len(n.children) != 3 {
		t.Fatalf("row 0 has %d children", len(n.children))
	}
}

// Elements that run application code or resolve state styles always build.
func TestIncrementalMemoSkipsCallbacksAndStateStyles(t *testing.T) {
	header := "a"
	root := newView(func(cx *Cx) Element {
		return Div().ID("root").Column().Child(
			Text(header),
			Div().ID("click").OnClick(func(*Cx) {}).Child(Text("click")),
			Div().ID("hover").HoverStyle(func(s *Style) { s.Background(red) }).Child(Text("hover")),
			Div().ID("outer").Child(Div().ID("button").OnClick(func(*Cx) {}).Child(Text("nested"))),
			Div().ID("links").Child(Rich(Span("link").Link(func(*Cx) {})).ID("rich")),
			Div().ID("plain").Child(Text("plain")))
	})
	h := NewHeadless(root, HeadlessOptions{Width: 400, Height: 300, verifyIncremental: true})
	defer h.Close()
	noErrors(t, h)
	before := map[string]*node{}
	for _, id := range []string{"root/click", "root/hover", "root/outer", "root/links", "root/plain"} {
		before[id] = presentedNode(h, id)
	}
	update(h, root, func() { header = "b" })
	noErrors(t, h)
	for id, old := range before {
		n := presentedNode(h, id)
		if memo := id == "root/plain"; (n.memo != nil) != memo || (n == old) != memo {
			t.Errorf("%s: memo %v, shared %v; want %v", id, n.memo != nil, n == old, memo)
		}
	}
}

// Element state the subtree reads, inherited input and in-place changes of
// a kept element all rebuild a memo.
func TestIncrementalMemoRebuildsChangedInputs(t *testing.T) {
	header, disabled, color := "a", false, red
	kept := Div().ID("kept").Height(10)
	root := newView(func(cx *Cx) Element {
		return Div().ID("root").Column().Child(
			Text(header),
			Div().ID("tip").Tooltip("Helpful text").Child(Text("tip")),
			Div().Disabled(disabled).TextColor(color).Child(Div().ID("child").Child(Text("child").ID("text"))),
			kept)
	})
	h := NewHeadless(root, HeadlessOptions{Width: 400, Height: 300, verifyIncremental: true})
	defer h.Close()
	noErrors(t, h)
	update(h, root, func() { header = "b" })
	noErrors(t, h)
	tip := presentedNode(h, "root/tip")
	if tip.memo == nil {
		t.Fatal("tooltip Div was not memoized")
	}

	// Showing the tooltip changes the Div's state: it builds and adds the layer.
	h.do(func() { h.w.setTooltip("root/tip"); h.w.markDirty() })
	noErrors(t, h)
	found := false
	h.Tree().Walk(func(n *SemNode) { found = found || n.Label == "Helpful text" })
	if !found || presentedNode(h, "root/tip") == tip {
		t.Errorf("tooltip shown = %v, rebuilt = %v", found, presentedNode(h, "root/tip") != tip)
	}

	child := presentedNode(h, "root/child")
	update(h, root, func() { disabled = true })
	noErrors(t, h)
	if n := presentedNode(h, "root/child/text"); n == nil || !n.disabled || presentedNode(h, "root/child") == child {
		t.Errorf("inherited disabled state was not rebuilt: %+v", n)
	}
	update(h, root, func() { color = blue })
	noErrors(t, h)
	if n := presentedNode(h, "root/child/text"); n.ts.color != blue {
		t.Errorf("inherited text color = %v, want %v", n.ts.color, blue)
	}

	update(h, root, func() { kept.Width(77) })
	noErrors(t, h)
	if n := presentedNode(h, "root/kept"); n.bounds.Width != 77 {
		t.Errorf("element changed in place kept width %v", n.bounds.Width)
	}
}

// Reordered memos are shared with their new parents; place copies the ones
// that moved, so the presented frame never changes.
func TestIncrementalMemoMovesSharedSubtrees(t *testing.T) {
	header, order := "a", []int{0, 1, 2}
	root := newView(func(cx *Cx) Element {
		list := Div().ID("list").Column()
		for _, i := range order {
			list.Child(Div().ID(fmt.Sprint("row", i)).Height(20).Child(Text(fmt.Sprint("row ", i)).ID("text")))
		}
		return Div().ID("root").Column().Child(Text(header), list)
	})
	h := NewHeadless(root, HeadlessOptions{Width: 400, Height: 300, verifyIncremental: true})
	defer h.Close()
	noErrors(t, h)
	update(h, root, func() { header = "b" })
	noErrors(t, h)
	rows := func() (out [3]*node) {
		for i := range out {
			out[i] = presentedNode(h, fmt.Sprint("root/list/row", i))
		}
		return out
	}
	old := rows()
	frames := make([]nodeFrame, len(old))
	for i, n := range old {
		frames[i] = n.nodeFrame
	}
	update(h, root, func() { order = []int{2, 1, 0} })
	noErrors(t, h)
	moved := rows()
	for i, n := range old {
		if !reflect.DeepEqual(n.nodeFrame, frames[i]) {
			t.Errorf("row %d: a later frame changed a presented node", i)
		}
	}
	if moved[1] != old[1] || moved[0] == old[0] || moved[2] == old[2] {
		t.Errorf("only the unmoved row should stay shared: %v", [3]bool{moved[0] == old[0], moved[1] == old[1], moved[2] == old[2]})
	}
	if moved[2].bounds.Y >= moved[0].bounds.Y || moved[0].memo == nil {
		t.Errorf("rows were not moved: %v %v", moved[2].bounds, moved[0].bounds)
	}
	update(h, root, func() { header = "c" })
	noErrors(t, h)
	if again := rows(); again != moved {
		t.Error("copied memos were not shared by the next frame")
	}
}

// A memo root moved to another parent (anonymous parents leave its ID
// unchanged) is copied alone, into the same slot: the nodes below it stay
// shared and resolve to the copy, and the presented root keeps its link. The
// new parent's width resizes the copy alone, whose hit region must follow.
func TestIncrementalMemoRootChangesParent(t *testing.T) {
	wrapped, header := false, "a"
	root := newView(func(cx *Cx) Element {
		card := Div().ID("card").Height(20).Child(Text("card").ID("text"))
		if wrapped {
			return Div().ID("root").Column().Child(Text(header), Div().Column().Width(300).Child(card))
		}
		return Div().ID("root").Column().Child(Text(header), card)
	})
	h := NewHeadless(root, HeadlessOptions{Width: 400, Height: 300, verifyIncremental: true})
	defer h.Close()
	noErrors(t, h)
	for _, wrap := range []bool{true, false} {
		old, text := presentedNode(h, "root/card"), presentedNode(h, "root/card/text")
		up := old.up
		var reused int
		h.do(func() { reused = h.w.reusedElems })
		update(h, root, func() { wrapped = wrap })
		noErrors(t, h)
		var slotErr error
		var n *node
		h.do(func() {
			f := h.w.presented
			p := f.byID.get("root")
			n = f.byID.get("root/card")
			if wrap {
				p = p.children[1]
			}
			if h.w.reusedElems == reused || n == old || n.slot != old.slot || old.up != up {
				t.Errorf("wrapped=%v: the moved memo root was not copied into its slot", wrap)
			}
			if f.byID.get("root/card/text") != text || f.parent(text) != n || f.parent(n) != p {
				t.Errorf("wrapped=%v: the moved memo is not shared under its new parent", wrap)
			}
			slotErr = checkSlots(h.w)
			if slotErr == nil {
				slotErr = checkHitIndex(f, rand.New(rand.NewSource(1)))
			}
		})
		if slotErr != nil {
			t.Fatal(slotErr)
		}
		update(h, root, func() { header += "x" })
		noErrors(t, h)
		if presentedNode(h, "root/card") != n {
			t.Errorf("wrapped=%v: the copied root was not shared by the next frame", wrap)
		}
	}
}

// Every field of a memoizable element, including fields added later, must
// either exclude the element from memos or take part in sameElement.
func TestIncrementalMemoElementFieldGuard(t *testing.T) {
	check := func(name string, el Element, fresh func() Element) {
		t.Helper()
		if !memoizable(fresh()) || !sameElement(fresh(), fresh()) {
			t.Fatalf("%s: a zero element must be memoizable and equal to another", name)
		}
		v := reflect.ValueOf(el).Elem()
		for _, path := range leafFields(v.Type(), nil) {
			changed := fresh()
			f := reflect.ValueOf(changed).Elem().FieldByIndex(path)
			reflect.NewAt(f.Type(), unsafe.Pointer(f.UnsafeAddr())).Elem().Set(nonzeroValue(t, f.Type()))
			if memoizable(changed) && (sameElement(changed, fresh()) || sameElement(fresh(), changed)) {
				t.Errorf("%s.%s: memos ignore the field; compare it in sameElement or exclude it in memoizable",
					name, v.Type().FieldByIndex(path).Name)
			}
		}
	}
	check("DivElement", &DivElement{}, func() Element { return &DivElement{} })
	check("TextElement", &TextElement{}, func() Element { return &TextElement{} })
	check("IconElement", &IconElement{}, func() Element { return &IconElement{} })
	bar := Div().ID("bar").Child(MenuBar())
	if memoizable(bar) || sameElement(bar, Div().ID("bar").Child(MenuBar())) {
		t.Fatal("a subtree reading App.SetMenus must be excluded from element memos")
	}
	span := reflect.TypeFor[TextSpan]()
	for i := range span.NumField() {
		changed := &TextElement{spans: make([]TextSpan, 1)}
		f := reflect.ValueOf(&changed.spans[0]).Elem().Field(i)
		reflect.NewAt(f.Type(), unsafe.Pointer(f.UnsafeAddr())).Elem().Set(nonzeroValue(t, f.Type()))
		zero := &TextElement{spans: make([]TextSpan, 1)}
		if memoizable(changed) && (sameElement(changed, zero) || sameElement(zero, changed)) {
			t.Errorf("TextSpan.%s: memos ignore the field; compare it in sameSpan or exclude it in memoText", span.Field(i).Name)
		}
	}
	extraT := reflect.TypeFor[spanExtra]()
	for i := range extraT.NumField() {
		changed := &TextElement{spans: []TextSpan{{extra: &spanExtra{}}}}
		f := reflect.ValueOf(changed.spans[0].extra).Elem().Field(i)
		reflect.NewAt(f.Type(), unsafe.Pointer(f.UnsafeAddr())).Elem().Set(nonzeroValue(t, f.Type()))
		zero := &TextElement{spans: []TextSpan{{extra: &spanExtra{}}}}
		if memoizable(changed) && (sameElement(changed, zero) || sameElement(zero, changed)) {
			t.Errorf("spanExtra.%s: memos ignore the field between non-nil extra records; compare it in sameSpanExtra", extraT.Field(i).Name)
		}
	}
	boxT := reflect.TypeFor[spanBox]()
	for i := range boxT.NumField() {
		changed := &TextElement{spans: []TextSpan{{extra: &spanExtra{box: &spanBox{}}}}}
		f := reflect.ValueOf(changed.spans[0].extra.box).Elem().Field(i)
		reflect.NewAt(f.Type(), unsafe.Pointer(f.UnsafeAddr())).Elem().Set(nonzeroValue(t, f.Type()))
		zero := &TextElement{spans: []TextSpan{{extra: &spanExtra{box: &spanBox{}}}}}
		if memoizable(changed) && (sameElement(changed, zero) || sameElement(zero, changed)) {
			t.Errorf("spanBox.%s: memos ignore the field between non-nil box records; compare it in sameSpanBox", boxT.Field(i).Name)
		}
	}
}

// leafFields lists the field index paths of t, descending into embedded
// structs (base).
func leafFields(t reflect.Type, prefix []int) [][]int {
	var out [][]int
	for i := range t.NumField() {
		path := append(slices.Clone(prefix), i)
		if f := t.Field(i); f.Anonymous && f.Type.Kind() == reflect.Struct {
			out = append(out, leafFields(f.Type, path)...)
		} else {
			out = append(out, path)
		}
	}
	return out
}

func nonzeroValue(t *testing.T, typ reflect.Type) reflect.Value {
	v := reflect.New(typ).Elem()
	switch typ.Kind() {
	case reflect.Bool:
		v.SetBool(true)
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		v.SetInt(1)
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64, reflect.Uintptr:
		v.SetUint(1)
	case reflect.Float32, reflect.Float64:
		v.SetFloat(1)
	case reflect.String:
		v.SetString("x")
	case reflect.Pointer:
		v.Set(reflect.New(typ.Elem()))
	case reflect.Func:
		v.Set(reflect.MakeFunc(typ, func([]reflect.Value) []reflect.Value {
			out := make([]reflect.Value, typ.NumOut())
			for i := range out {
				out[i] = reflect.Zero(typ.Out(i))
			}
			return out
		}))
	case reflect.Slice:
		v.Set(reflect.MakeSlice(typ, 1, 1))
	case reflect.Map:
		v.Set(reflect.MakeMap(typ))
	case reflect.Array:
		v.Index(0).Set(nonzeroValue(t, typ.Elem()))
	case reflect.Struct:
		f := v.Field(0)
		reflect.NewAt(f.Type(), unsafe.Pointer(f.UnsafeAddr())).Elem().Set(nonzeroValue(t, f.Type()))
	case reflect.Interface:
		for _, c := range []any{1, &Action{}, &DivElement{}, IconCheck} {
			if reflect.TypeOf(c).Implements(typ) {
				v.Set(reflect.ValueOf(c))
				return v
			}
		}
		t.Fatalf("no value for interface %v", typ)
	default:
		t.Fatalf("no value for %v", typ)
	}
	return v
}

// List rows reused through memos are measured as placed: place copies a moved
// shared row, and the copy has the new height. Neither the frame nor a list
// spec closure keeps a reference to the presented rows or the builder, which
// would keep every earlier frame alive through their parents.
func TestIncrementalMemoListRowsAsPlaced(t *testing.T) {
	side := float32(0)
	text := strings.Repeat("lorem ipsum dolor sit amet ", 3)
	items := intKeys(40)
	v := newView(func(cx *Cx) Element {
		l := List("list", Slice(items, rowKey), func(cx *Cx, r rowItem, i int) Element {
			return Div().Padding(4).Child(Text(text).ID("t"))
		}).Grow(1).EstimatedRowHeight(30)
		return Div().ID("root").Row().SizeFull().Child(Div().Width(side), l)
	})
	h := NewHeadless(v, HeadlessOptions{Width: 400, Height: 300, verifyIncremental: true})
	defer h.Close()
	noErrors(t, h)
	first := weak.Make(presentedNode(h, "root/list"))
	func() {
		row := presentedNode(h, "root/list/0")
		update(h, v, func() { side = 200 })
		noErrors(t, h)
		if presentedNode(h, "root/list/0").nodeBuild != row.nodeBuild {
			t.Fatal("the first row was not reused")
		}
	}()
	vlCovered(t, h, len(items))
	for range 4 {
		h.do(func() {
			st := h.w.state("root/list")
			st.setScrollY(st.scroll.Y + 37)
			h.w.markDirty()
		})
		noErrors(t, h)
	}
	vlCovered(t, h, len(items))
	runtime.GC()
	if first.Value() != nil {
		t.Error("the first frame's list is still reachable")
	}
}

// A rebuilt view whose root element is reused can still move: its cache keeps
// the root as placed, which a later reuse of the view shares.
func TestIncrementalMemoViewRootAsPlaced(t *testing.T) {
	side := float32(0)
	child := newView(func(cx *Cx) Element {
		return Div().ID("card").Padding(4).Child(Text("card").ID("t"))
	})
	root := newView(func(cx *Cx) Element {
		return Div().ID("root").Row().Child(Div().Width(side), Embed(child))
	})
	h := NewHeadless(root, HeadlessOptions{Width: 300, Height: 200, verifyIncremental: true})
	defer h.Close()
	noErrors(t, h)
	old := presentedNode(h, "root/card")
	h.do(func() {
		side = 50
		h.w.invalidate(root)
		h.w.invalidate(child)
		h.w.produceFrame(true)
	})
	noErrors(t, h)
	card := presentedNode(h, "root/card")
	if card.nodeBuild != old.nodeBuild || card == old {
		t.Fatal("the card was not reused and moved")
	}
	h.do(func() {
		if h.w.views[child].build.root != card {
			t.Error("the view cache keeps the card from before place moved it")
		}
	})
	update(h, root, func() { side = 80 })
	noErrors(t, h)
}

// A memo keeps the latest equal element and its nodes keep none (D119): an
// earlier Render output is not retained, whether the memos within were
// visited (their parent rebuilt) or renewed with a reused parent.
func TestIncrementalMemoKeepsLatestOutput(t *testing.T) {
	header, label := "a", "x"
	var kept []weak.Pointer[DivElement] // rows 1 and 2 and their inner Divs
	record := true
	root := newView(func(cx *Cx) Element {
		list := Div().ID("list").Column()
		for i := range 3 {
			text := "row"
			if i == 0 {
				text = label
			}
			inner := Div().ID("inner").Child(Text("inner"))
			row := Div().ID(fmt.Sprint("row", i)).Child(Text(text), Div().Child(inner))
			if record && i != 0 {
				kept = append(kept, weak.Make(row), weak.Make(inner))
			}
			list.Child(row)
		}
		return Div().ID("root").Column().Child(Text(header), list)
	})
	h := NewHeadless(root, HeadlessOptions{Width: 400, Height: 300, verifyIncremental: true})
	defer h.Close()
	noErrors(t, h)
	ids := []string{"root/list/row1", "root/list/row2", "root/list/row1/inner", "root/list/row2/inner"}
	snapshot := func() map[string]*node {
		s := make(map[string]*node)
		for _, id := range ids {
			s[id] = presentedNode(h, id)
		}
		return s
	}
	// step checks that the change reuses the rows and their inner Divs, and
	// that the elements recorded before it are no longer reachable.
	step := func(name string, change func()) {
		t.Helper()
		before, old := snapshot(), kept
		kept = nil
		update(h, root, change)
		noErrors(t, h)
		for id, n := range before {
			if presentedNode(h, id) != n {
				t.Errorf("%s: %s was rebuilt", name, id)
			}
		}
		runtime.GC()
		for i, p := range old {
			if p.Value() != nil {
				t.Errorf("%s: element %d of an earlier output is still reachable", name, i)
			}
		}
	}
	// The list rebuilds; its unchanged rows are visited and reused.
	step("row changed", func() { label = "y" })
	record = false
	// The list is reused, so the rows are not visited: renewing them moves
	// them off the output recorded above. The next rebuild of the list
	// compares its rows with the renewed elements.
	list := presentedNode(h, "root/list")
	step("list reused", func() { header = "b" })
	if presentedNode(h, "root/list") != list {
		t.Error("the unchanged list was rebuilt")
	}
	step("renewed rows", func() { label = "z" })
}

// Building a view's output again without Render reuses its memos: the same
// element of the same output is unchanged (as for view builds, D106).
func TestIncrementalMemoSameOutput(t *testing.T) {
	header := "a"
	root := newView(func(cx *Cx) Element {
		return Div().ID("root").Column().Child(Text(header), Div().ID("card").Child(Text("card")))
	})
	h := NewHeadless(root, HeadlessOptions{Width: 400, Height: 300, verifyIncremental: true})
	defer h.Close()
	noErrors(t, h)
	update(h, root, func() { header = "b" }) // the card is reused: its memo moves to this output
	noErrors(t, h)
	for _, step := range []string{"after reuse", "after rebuild"} {
		card := presentedNode(h, "root/card")
		var reused, renders int
		h.do(func() {
			reused, renders = h.w.reusedElems, h.w.renders
			h.w.dropViewBuild(h.w.views[root]) // as after a color repaint
			h.w.markDirty()
		})
		noErrors(t, h)
		var nowReused, nowRenders int
		h.do(func() { nowReused, nowRenders = h.w.reusedElems, h.w.renders })
		if nowRenders != renders || nowReused == reused || presentedNode(h, "root/card") != card {
			t.Errorf("%s: renders %d -> %d, reused memos %d -> %d", step, renders, nowRenders, reused, nowReused)
		}
	}
}

// Hovering a static memo's Div directly emits zero invalid frames (D3569),
// while markPaintState / state-repaint of a memo's Div repaints without its
// element: its resolved style is its built one, or its color target while a
// transition animates.
func TestIncrementalMemoRepaint(t *testing.T) {
	color := red
	root := newView(func(cx *Cx) Element {
		row := Div().ID("row").Size(40).Background(color)
		row.Transition(200 * time.Millisecond)
		return Div().ID("root").Column().Child(row, Div().ID("other").Size(40).HoverStyle(func(s *Style) { s.Background(green) }))
	})
	h := NewHeadless(root, HeadlessOptions{Width: 400, Height: 300, ManualClock: true, verifyIncremental: true})
	defer h.Close()
	noErrors(t, h)
	update(h, root, func() {})
	noErrors(t, h)
	if n := presentedNode(h, "root/row"); n.memo == nil || n.sourceDiv != nil {
		t.Fatal("the row is not a memo without an element")
	}
	var old *frame
	var beforeGen uint64
	h.do(func() { old = h.w.presented; beforeGen = h.w.gen })
	if err := h.Hover("root/row"); err != nil {
		t.Fatal(err)
	}
	h.do(func() {
		if h.w.presented != old || h.w.gen != beforeGen || h.w.needsFrame {
			t.Fatalf("hovering unsubscribed memo produced frame: gen %d->%d needsFrame=%v", beforeGen, h.w.gen, h.w.needsFrame)
		}
		h.w.markPaintState("root/row")
	})
	noErrors(t, h)
	h.do(func() {
		if f := h.w.presented; f == old || !f.repainted {
			t.Error("state repaint of a memo did not repaint")
		}
	})

	update(h, root, func() { color = blue })
	h.Advance(50 * time.Millisecond)
	noErrors(t, h)
	if err := h.Hover("root/other"); err != nil {
		t.Fatal(err)
	}
	h.do(func() {
		old = h.w.presented
		beforeGen = h.w.gen
	})
	if err := h.Hover("root/row"); err != nil {
		t.Fatal(err)
	}
	// Leaving root/other (HoverStyle) emits a frame; hovering root/row while on a
	// non-subscribed node emits zero frames, and markPaintState repaints the memo.
	h.Advance(time.Second)
	noErrors(t, h)
	h.do(func() {
		beforeGen = h.w.gen
	})
	if err := h.Hover("root/row"); err != nil {
		t.Fatal(err)
	}
	h.do(func() {
		if h.w.gen != beforeGen {
			t.Errorf("re-hovering memo produced frame %d->%d", beforeGen, h.w.gen)
		}
		h.w.markPaintState("root/row")
	})
	h.Advance(time.Second)
	noErrors(t, h)
	h.do(func() {
		f := h.w.presented
		n := f.byID.get("root/row")
		bg := n.style.bg
		if s, ok := f.paintOverrides[n]; ok {
			bg = s.bg
		}
		if !f.repainted || bg != blue {
			t.Errorf("repainted %v, row background %v, want %v", f.repainted, bg, blue)
		}
	})
}

// Equal field values with distinct declaration bits across set[0] and set[1]
// (undeclared vs PaddingLeft(0) vs PaddingStart(0), or undeclared vs Shadow(BoxShadow{}))
// must never be falsely reused across element memos.
func TestIncrementalMemoStyleBitsDifference(t *testing.T) {
	var base, padLeft, padStart, shadowZero, roleInherit, roleTitle, elevNone, elevRaised Style
	padLeft.PaddingLeft(0)
	padStart.PaddingStart(0)
	shadowZero.Shadow(BoxShadow{})
	roleInherit.TextRole(TextRoleInherit)
	roleTitle.TextRole(TextRoleTitle)
	elevNone.Elevation(ElevationNone)
	elevRaised.Elevation(ElevationRaised)

	dBase := Div().ID("box")
	dLeft := Div().ID("box").PaddingLeft(0)
	dStart := Div().ID("box").PaddingStart(0)
	dShadow := Div().ID("box")
	dShadow.Shadow(BoxShadow{})
	dRoleInherit := Div().ID("box").TextRole(TextRoleInherit)
	dRoleTitle := Div().ID("box").TextRole(TextRoleTitle)
	dElevNone := Div().ID("box").Elevation(ElevationNone)
	dElevRaised := Div().ID("box").Elevation(ElevationRaised)
	if sameElement(dBase, dLeft) || sameElement(dBase, dStart) || sameElement(dLeft, dStart) || sameElement(dBase, dShadow) ||
		sameElement(dBase, dRoleInherit) || sameElement(dRoleInherit, dRoleTitle) ||
		sameElement(dBase, dElevNone) || sameElement(dElevNone, dElevRaised) {
		t.Fatal("sameElement confused distinct style declaration bits with zero values")
	}
	if base == padLeft || base == padStart || padLeft == padStart || base == shadowZero ||
		base == roleInherit || roleInherit == roleTitle || base == elevNone || elevNone == elevRaised {
		t.Fatal("Styles with distinct declaration bits compared equal")
	}

	mode := 0
	root := newView(func(*Cx) Element {
		child := Div().ID("box").Width(40).Height(20)
		switch mode {
		case 1:
			child.PaddingLeft(0)
		case 2:
			child.PaddingStart(0)
		case 3:
			child.Shadow(BoxShadow{})
		case 4:
			child.Radius(0)
		case 5:
			child.RadiusTopLeft(0)
		case 6:
			child.RadiusTopStart(0)
		case 7:
			child.Radius(4)
		case 8:
			child.RadiusTopStart(4).RadiusTopEnd(4).RadiusBottomEnd(4).RadiusBottomStart(4)
		case 9:
			child.TextRole(TextRoleInherit)
		case 10:
			child.TextRole(TextRoleTitle)
		case 11:
			child.Elevation(ElevationNone)
		case 12:
			child.Elevation(ElevationRaised)
		}
		return Div().ID("root").Child(Div().ID("wrap").Child(child))
	})
	h := NewHeadless(root, HeadlessOptions{Width: 200, Height: 100, verifyIncremental: true})
	defer h.Close()
	noErrors(t, h)

	for _, next := range []struct {
		mode int
		set0 uint64
		set1 uint64
	}{
		{1, sWidth | sHeight | sPadLeft, 0},
		{2, sWidth | sHeight, sPadStart},
		{3, sWidth | sHeight, sShadow},
		{4, sWidth | sHeight, sRadiusPhys},
		{5, sWidth | sHeight, sRadiusTopLeft},
		{6, sWidth | sHeight, sRadiusTopStart},
		{7, sWidth | sHeight, sRadiusPhys},
		{8, sWidth | sHeight, sRadiusLogical},
		{9, sWidth | sHeight, sTextRole},
		{10, sWidth | sHeight, sTextRole},
		{11, sWidth | sHeight, sElevation},
		{12, sWidth | sHeight, sElevation},
		{0, sWidth | sHeight, 0},
	} {
		var reusedBefore int
		h.do(func() { reusedBefore = h.w.reusedElems })
		update(h, root, func() { mode = next.mode })
		noErrors(t, h)
		h.do(func() {
			if h.w.reusedElems != reusedBefore {
				t.Errorf("mode %d falsely reused memo despite different style bits (reused %d -> %d)",
					next.mode, reusedBefore, h.w.reusedElems)
			}
			n := h.w.presented.byID.get("root/wrap/box")
			if n.style.set != ([2]uint64{next.set0, next.set1}) {
				t.Errorf("mode %d node style bits = %#x, want [%#x %#x]",
					next.mode, n.style.set, next.set0, next.set1)
			}
		})
	}
}

func TestIncrementalMemoTransitionDelayNormalization(t *testing.T) {
	dNeg := Div().ID("box").Width(40).Height(20).Transition(-5 * time.Millisecond).Delay(-10 * time.Millisecond)
	dZero := Div().ID("box").Width(40).Height(20).Transition(0).Delay(0)
	dOmit := Div().ID("box").Width(40).Height(20)
	if !sameElement(dNeg, dZero) {
		t.Fatal("sameElement treated normalized negative Transition/Delay differently from explicit 0")
	}
	if sameElement(dZero, dOmit) {
		t.Fatal("sameElement confused Transition(0) with omitted Transition")
	}

	mode := 0
	root := newView(func(*Cx) Element {
		child := Div().ID("box").Width(40).Height(20)
		switch mode {
		case 0:
			child.Transition(-5 * time.Millisecond).Delay(-10 * time.Millisecond)
		case 1:
			child.Transition(0).Delay(0)
		case 2:
			// Omitted Transition/Delay (distinct from explicit 0).
		}
		return Div().ID("root").Child(Div().ID("wrap").Child(child))
	})
	h := NewHeadless(root, HeadlessOptions{Width: 200, Height: 100, verifyIncremental: true})
	defer h.Close()
	noErrors(t, h)

	var reusedBefore int
	h.do(func() { reusedBefore = h.w.reusedElems })
	update(h, root, func() { mode = 1 })
	noErrors(t, h)
	h.do(func() {
		if h.w.reusedElems <= reusedBefore {
			t.Fatalf("normalized Transition(-5ms).Delay(-10ms) -> Transition(0).Delay(0) failed to reuse memo (%d -> %d)",
				reusedBefore, h.w.reusedElems)
		}
		reusedBefore = h.w.reusedElems
	})

	update(h, root, func() { mode = 2 })
	noErrors(t, h)
	h.do(func() {
		if h.w.reusedElems != reusedBefore {
			t.Fatalf("explicit 0 -> omitted Transition falsely reused memo (%d -> %d)", reusedBefore, h.w.reusedElems)
		}
	})
}

// windowBoundsOf returns the window bounds of the presented node with the
// ID: its content-space bounds moved by the plain scroll containers above it.
func windowBoundsOf(h *Headless, id string) Rect {
	var r Rect
	h.do(func() { f := h.w.presented; r = f.windowBounds(f.byID.get(id)) })
	return r
}

func TestIncrementalMemoDocumentSemantics(t *testing.T) {
	if !sameElement(Div().ID("d").Role(RoleDocument), Div().ID("d").Role(RoleDocument)) {
		t.Fatal("equal RoleDocument Divs did not match in sameElement")
	}
	if !sameElement(Div().ID("h").HeadingLevel(2), Div().ID("h").HeadingLevel(2)) {
		t.Fatal("equal HeadingLevel Divs did not match in sameElement")
	}
	if sameElement(Div().ID("h").HeadingLevel(2), Div().ID("h").HeadingLevel(3)) {
		t.Fatal("different HeadingLevel values compared equal in sameElement")
	}
	if sameElement(Div().ID("h").HeadingLevel(2), Div().ID("h")) {
		t.Fatal("HeadingLevel(2) compared equal to unset Div in sameElement")
	}
	if sameElement(Div().ID("r").Role(RoleArticle), Div().ID("r").Role(RoleBlockquote)) {
		t.Fatal("different document roles compared equal in sameElement")
	}
	if !sameElement(Div().ID("c").Role(RoleCode), Div().ID("c").Role(RoleCode)) {
		t.Fatal("equal RoleCode Divs did not match in sameElement")
	}
	if sameElement(Div().ID("c").Role(RoleCode), Div().ID("c").Role(RoleParagraph)) {
		t.Fatal("RoleCode compared equal to RoleParagraph in sameElement")
	}
	if sameElement(
		Rich(Span("go test").SemanticRole(SpanRoleCode)).ID("s"),
		Rich(Span("go test").SemanticRole(SpanRoleStrong)).ID("s"),
	) {
		t.Fatal("different SpanRole values compared equal in sameElement")
	}
	if sameElement(Divider().ID("s"), Divider().ID("s").Role(RoleSeparator)) {
		t.Fatal("Divider compared equal to Divider.Role(RoleSeparator) in sameElement")
	}

	header := "v0"
	headingLvl := 2
	docRole := RoleArticle
	sepSemantic := true
	v := newView(func(*Cx) Element {
		sep := Divider().ID("sep")
		if sepSemantic {
			sep.Role(RoleSeparator)
		}
		return Div().ID("root").Column().Gap(4).Child(
			Text(header).ID("hdr"),
			Div().ID("static-doc").Role(RoleDocument).Child(
				Div().ID("static-p").Role(RoleParagraph).Child(Text("Static paragraph")),
				Div().ID("static-list").Role(RoleList).Child(
					Div().ID("static-li").Role(RoleListItem).Child(Text("Static item")),
				),
			),
			Div().ID("mut-head").HeadingLevel(headingLvl).Child(Text("Mutable heading")),
			Div().ID("mut-block").Role(docRole).Child(Text("Mutable block")),
			sep,
		)
	})
	h := NewHeadless(v, HeadlessOptions{Width: 420, Height: 320, verifyIncremental: true})
	defer h.Close()
	noErrors(t, h)

	// Rebuilding only sibling header must memo-reuse the document subtree, heading, and separator.
	beforeDoc := presentedNode(h, "root/static-doc")
	beforeHead := presentedNode(h, "root/mut-head")
	beforeSep := presentedNode(h, "root/sep")
	var reusedBefore int
	h.do(func() { reusedBefore = h.w.reusedElems })
	update(h, v, func() { header = "v1" })
	noErrors(t, h)
	h.do(func() {
		if h.w.reusedElems <= reusedBefore {
			t.Fatalf("expected document elements to be memo-reused (before=%d, after=%d)", reusedBefore, h.w.reusedElems)
		}
	})
	if presentedNode(h, "root/static-doc") != beforeDoc ||
		presentedNode(h, "root/mut-head") != beforeHead ||
		presentedNode(h, "root/sep") != beforeSep {
		t.Fatal("unchanged document memo nodes were rebuilt instead of shared")
	}

	// Mutating HeadingLevel invalidates memo and updates semantic level & revision.
	rev := h.Rev()
	update(h, v, func() { headingLvl = 4 })
	noErrors(t, h)
	if h.Rev() == rev || h.Find("root/mut-head").Level != 4 || presentedNode(h, "root/mut-head") == beforeHead {
		t.Fatalf("HeadingLevel 2->4 did not invalidate memo and update level: %+v", h.Find("root/mut-head"))
	}
	if presentedNode(h, "root/static-doc") != beforeDoc {
		t.Fatal("mutating sibling heading broke static-doc memo sharing")
	}

	// Clearing HeadingLevel(0) withdraws implicit RoleHeading.
	rev = h.Rev()
	update(h, v, func() { headingLvl = 0 })
	noErrors(t, h)
	if h.Rev() == rev {
		t.Fatal("clearing HeadingLevel(0) did not update semantic revision")
	}
	if n := h.Find("root/mut-head"); n == nil || n.Role != string(RoleGroup) || n.Level != 0 {
		t.Fatalf("cleared mut-head = %+v, want RoleGroup Level 0", n)
	}

	// Mutating document role and separator semantic role updates semantics accurately.
	update(h, v, func() {
		docRole = RoleBlockquote
		sepSemantic = false
	})
	noErrors(t, h)
	if n := h.Find("root/mut-block"); n == nil || n.Role != string(RoleBlockquote) {
		t.Fatalf("mut-block = %+v, want RoleBlockquote", n)
	}
	if n := h.Find("root/sep"); n == nil || n.Role != string(RoleGroup) {
		t.Fatalf("plain Divider with ID = %+v, want RoleGroup", n)
	}
}

// A reused inner memo must still invalidate all its enclosing memos, without
// storing a copy of its reads at every level.
func TestIncrementalMemoDeepReads(t *testing.T) {
	const depth = 64
	width := float32(100)
	root := newView(func(*Cx) Element {
		d := Div().ID("tip").Tooltip("Nested tip").Size(20)
		for range depth - 1 {
			d = Div().ID("m").Child(d)
		}
		return d.Width(width)
	})
	h := NewHeadless(root, HeadlessOptions{Width: 200, Height: 100, verifyIncremental: true})
	defer h.Close()
	noErrors(t, h)
	id := strings.Repeat("m/", depth-1) + "tip"
	tip := presentedNode(h, id)
	check := func() *node {
		t.Helper()
		outer := presentedNode(h, "m")
		m := outer.memo
		reads := 0
		for i := range depth {
			if m == nil {
				t.Fatalf("missing memo at depth %d", i)
			}
			reads += len(m.reads)
			if i < depth-1 {
				if len(m.inner) != 1 {
					t.Fatalf("inner memos at depth %d = %d", i, len(m.inner))
				}
				m = m.inner[0]
			}
		}
		if reads != depth {
			t.Errorf("stored %d reads for %d Divs, want one per Div", reads, depth)
		}
		return outer
	}
	check()
	update(h, root, func() { width++ })
	outer := check()
	if n := presentedNode(h, id); n.nodeBuild != tip.nodeBuild {
		t.Fatal("unchanged inner memo was rebuilt")
	}
	update(h, root, func() {})
	if presentedNode(h, "m") != outer {
		t.Fatal("unchanged outer memo was rebuilt")
	}
	h.do(func() { h.w.setTooltip(id); h.w.markDirty() })
	noErrors(t, h)
	found := false
	h.Tree().Walk(func(n *SemNode) { found = found || n.Label == "Nested tip" })
	if !found || presentedNode(h, "m") == outer {
		t.Fatal("nested state change did not rebuild the enclosing memo")
	}
}

func BenchmarkIncrementalMemoDepth(b *testing.B) {
	for _, depth := range []int{64, 256, 1024} {
		b.Run(fmt.Sprint(depth), func(b *testing.B) {
			width := float32(100)
			root := newView(func(*Cx) Element {
				d := Div().ID("m").Width(width)
				for range depth - 1 {
					d = Div().ID("m").Width(width).Child(d)
				}
				return d
			})
			h := NewHeadless(root, HeadlessOptions{Width: 200, Height: 100})
			defer h.Close()
			b.ReportAllocs()
			for b.Loop() {
				update(h, root, func() { width = 201 - width })
			}
			if errs := h.Errors(); len(errs) != 0 {
				b.Fatal(errs)
			}
			reads := 0
			for m := presentedNode(h, "m").memo; m != nil; m = m.inner[0] {
				reads += len(m.reads)
				if len(m.inner) == 0 {
					break
				}
			}
			b.ReportMetric(float64(reads), "reads/frame")
		})
	}
}
