package ui

import (
	"fmt"
	"math"
	"reflect"
	"runtime"
	"strings"
	"testing"
	"weak"
)

func TestValueEqualityAndUpdate(t *testing.T) {
	type inner struct{ label string }
	type record struct {
		inner
		n [2]complex64
	}
	var pure Value[record]
	x := record{inner{"hello"}, [2]complex64{1i, 0}}
	pure.Set(x)
	pure.Set(x)
	if pure.source.version != 1 {
		t.Fatal("equal pure struct notified readers")
	}
	var pointer Value[*int]
	p := new(int)
	pointer.Set(p)
	*p = 3
	pointer.Set(p)
	var dynamic Value[any]
	dynamic.Set([]int{1})
	dynamic.Set([]int{1})
	var list Value[[]int]
	list.Set(nil)
	list.Update(func(s *[]int) { *s = append(*s, 7) })
	var number Value[float64]
	number.Set(math.NaN())
	number.Set(math.NaN())
	for name, version := range map[string]uint64{"pointer": pointer.source.version, "interface": dynamic.source.version,
		"slice": list.source.version, "NaN": number.source.version} {
		if version != 2 {
			t.Errorf("%s advanced %d times, want 2", name, version)
		}
	}
	if list.value[0] != 7 {
		t.Fatal("Update did not mutate the stored slice")
	}
	for _, typ := range []reflect.Type{reflect.TypeFor[struct{ p *int }](), reflect.TypeFor[map[string]int](),
		reflect.TypeFor[chan int](), reflect.TypeFor[func()](), reflect.TypeFor[[0]*int]()} {
		if pureValueType(typ) {
			t.Errorf("%s counts as a pure value", typ)
		}
	}
}

func TestValueReaderSwapDeletion(t *testing.T) {
	var shared, firstRead valueSource
	var readers [5]valueReader
	for i := range readers {
		r := &readers[i]
		r.w, r.phase = &windowRuntime{}, valueRows
		r.reads = []valueRead{{source: &firstRead}, {source: &shared}}
		// The working set has a different order. The back index must point
		// into the committed set throughout the removal and the next Set.
		r.next = []valueRead{{source: &shared}}
		shared.subscribe(r, 1)
	}
	check := func(want ...int) {
		t.Helper()
		shared.changed()
		seen := make([]int, 0, len(want))
		for i := range readers {
			if readers[i].w.needsFrame {
				seen = append(seen, i)
				readers[i].w.needsFrame = false
			}
		}
		if !reflect.DeepEqual(seen, want) {
			t.Fatalf("notified readers %v, want %v", seen, want)
		}
	}
	shared.unsubscribe(&readers[2], 1)
	check(0, 1, 3, 4)
	shared.unsubscribe(&readers[4], 1) // moved from the end to reader 2's slot
	check(0, 1, 3)
	shared.unsubscribe(&readers[0], 1)
	check(1, 3)
	shared.subscribe(&readers[2], 1) // reuse the vacant inline slot
	check(1, 2, 3)
}

func TestValueFailedFrameKeepsCommittedReaders(t *testing.T) {
	var value, other Value[int]
	root := newView(func(cx *Cx) Element {
		n := value.Get(cx)
		if n == 1 {
			other.Get(cx)
			return Div().Child(Text("x").ID("duplicate")).Child(Text("y").ID("duplicate"))
		}
		return Text(fmt.Sprint(n)).ID("result")
	})
	h := headless(t, root)
	noErrors(t, h)
	before := h.w.presented
	h.Run(func(*App) { value.Set(1) })
	if h.w.presented != before || len(h.Errors()) != 1 || other.source.first != nil || value.source.first == nil {
		t.Fatalf("failed frame changed presentation or subscriptions: %v", h.Errors())
	}
	h.Run(func(*App) { value.Set(2) })
	if got := h.w.presented.byID.get("result").text; got != "2" {
		t.Fatalf("retry displayed %q, want 2", got)
	}
}

func TestValueReadsFollowCommittedOutput(t *testing.T) {
	var choose, left, right Value[int]
	v := newView(func(cx *Cx) Element {
		source := &left
		if choose.Get(cx) != 0 {
			source = &right
		}
		return Text(fmt.Sprint(source.Get(cx))).ID("result")
	})
	h := headless(t, v)
	h.Run(func(*App) { choose.Set(1) })
	before := h.w.gen
	h.Run(func(*App) { left.Set(2) })
	if h.w.gen != before || left.source.first != nil {
		t.Fatal("a removed read still schedules its window")
	}
	h.Run(func(*App) { right.Update(func(n *int) { *n = 9 }) })
	if got := h.w.presented.byID.get("result").text; got != "9" {
		t.Fatalf("replacement reader displayed %q", got)
	}
	noErrors(t, h)
}

func TestValueListAndCanvasReads(t *testing.T) {
	var row, paint Value[int]
	h := headless(t, newView(func(*Cx) Element {
		return Div().Column().
			Child(List("list", Slice([]string{"one"}, func(s string) string { return s }), func(cx *Cx, _ string, _ int) Element {
				return Text(fmt.Sprint(row.Get(cx))).ID("value")
			}).RowHeight(20).Height(36)).
			Child(Canvas(func(p *Painter) {
				p.FillRect(0, 0, float32(1+paint.Get(p)), 2, RGB(0))
			}).Height(20).Width(40))
	}))
	renders := h.Renders()
	h.Run(func(*App) { row.Set(3) })
	if n := h.w.presented.byID.get("list/one/value"); n == nil || n.text != "3" || h.Renders() != renders {
		t.Fatal("row read did not rebuild the listing with its owner's cached Render")
	}
	layouts, before := h.w.layouts, h.w.presented.scene
	h.Run(func(*App) { paint.Set(8) })
	if h.w.layouts != layouts || !h.w.presented.repainted || reflect.DeepEqual(h.w.presented.scene, before) {
		t.Fatal("Canvas read did not change the scene on a repaint-only frame")
	}
	noErrors(t, h)
}

func TestValueRejectsWritesDuringFrames(t *testing.T) {
	t.Run("Render", func(t *testing.T) {
		var v Value[int]
		h := headless(t, newView(func(cx *Cx) Element {
			if v.Get(cx) == 1 {
				v.Update(func(x *int) { *x = 9 })
			}
			return Div()
		}))
		before := h.w.presented
		h.Run(func(*App) { v.Set(1) })
		if h.w.presented != before || v.value != 1 || len(h.Errors()) != 1 || !strings.Contains(h.Errors()[0].Error(), "Value write") {
			t.Fatalf("write from Render changed the frame or value: %v", h.Errors())
		}
	})
	t.Run("paint and repaint", func(t *testing.T) {
		var v Value[int]
		h := headless(t, newView(func(*Cx) Element {
			return Canvas(func(p *Painter) {
				if v.Get(p) == 1 {
					v.Set(1) // even an equal write is a frame error
				}
			}).Width(20).Height(20)
		}))
		before := h.w.presented
		h.Run(func(*App) { v.Set(1) })
		h.Run(func(*App) { h.w.markDirty() })
		errs := h.Errors()
		if h.w.presented != before || len(errs) != 2 {
			t.Fatalf("failed Canvas write did not preserve both frames: %v", errs)
		}
		for _, err := range errs {
			if !strings.Contains(err.Error(), "Value write") {
				t.Fatal(err)
			}
		}
		h.Run(func(*App) { v.Set(2) })
		if h.w.presented == before {
			t.Fatal("a corrected Canvas write did not retry")
		}
	})
}

type valueWritingComponent struct {
	ComponentBase
	value *Value[int]
}

func (c *valueWritingComponent) Build(cx *Cx) Element {
	if c.value.Get(cx) != 0 {
		c.value.Set(0)
	}
	return Div()
}

func TestValueRejectsComponentAndRowWrites(t *testing.T) {
	for _, in := range []string{"component", "row"} {
		t.Run(in, func(t *testing.T) {
			var value Value[int]
			h := headless(t, newView(func(*Cx) Element {
				c := &valueWritingComponent{value: &value}
				if in == "component" {
					return c
				}
				return List("list", Slice([]string{"one"}, func(s string) string { return s }),
					func(cx *Cx, _ string, _ int) Element { return c.Build(cx) }).RowHeight(20)
			}))
			noErrors(t, h)
			before := h.w.presented
			h.Run(func(*App) { value.Set(1) })
			if errs := h.Errors(); len(errs) != 1 || !strings.Contains(errs[0].Error(), "Value write") ||
				h.w.presented != before || value.value != 1 {
				t.Fatalf("failed %s write changed presentation or state: %v", in, errs)
			}
			h.Run(func(*App) { value.Set(0) })
			if h.w.presented == before {
				t.Fatal("a correcting write did not retry")
			}
		})
	}
}

func TestValueEventReadDoesNotBindOrSubscribe(t *testing.T) {
	var value Value[int]
	value.Set(1)
	read := 0
	h := headless(t, newView(func(*Cx) Element {
		return Button("read", "Read").OnClick(func(cx *Cx) { read = value.Get(cx) })
	}))
	if err := h.Click("read"); err != nil {
		t.Fatal(err)
	}
	if read != 1 || value.source.app.Load() != nil {
		t.Fatal("event read did not return the unbound value")
	}
	before := h.w.gen
	h.Run(func(*App) { value.Set(2) })
	if h.w.gen != before {
		t.Fatal("event read subscribed its window")
	}
}

func TestValueMissingNotifyCheckSuppressesWrites(t *testing.T) {
	var v Value[int]
	root := newView(func(cx *Cx) Element {
		n := v.Get(cx)
		if cx.w.rechecking {
			v.Set(4)
			v.Update(func(intPtr *int) { *intPtr = 5 })
		}
		return Text(fmt.Sprint(n))
	})
	h := NewHeadless(root, HeadlessOptions{verifyNotify: true})
	defer h.Close()
	noErrors(t, h)
	if v.value != 0 || v.source.version != 0 {
		t.Fatal("missing-Notify diagnostic mutated a Value")
	}
}

func TestValueUnboundWritesDuringConcurrentNotifyChecks(t *testing.T) {
	var trigger, suppressed, independent Value[int]
	started, finish := make(chan struct{}), make(chan struct{})
	h := NewHeadless(newView(func(cx *Cx) Element {
		if trigger.Get(cx) == 1 && cx.w.rechecking {
			suppressed.Set(4)
			suppressed.Update(func(x *int) { *x = 6 })
			close(started)
			<-finish
		}
		return Div()
	}), HeadlessOptions{verifyNotify: true})
	defer h.Close()
	other := headless(t, newView(func(*Cx) Element { return Div() }))
	done := make(chan struct{})
	go func() { h.Run(func(*App) { trigger.Set(1) }); close(done) }()
	<-started
	other.Run(func(*App) {
		independent.Set(4)
		independent.Update(func(x *int) { *x += 2 })
	})
	close(finish)
	<-done
	noErrors(t, h)
	noErrors(t, other)
	if suppressed.value != 0 || suppressed.source.version != 0 || independent.value != 6 || independent.source.version != 2 {
		t.Fatal("unbound writes did not respect the diagnostic callback's dynamic scope")
	}
}

func TestValueApplicationsHaveIndependentFramePhases(t *testing.T) {
	var first, second Value[int]
	inRender, finish := make(chan struct{}), make(chan struct{})
	h := headless(t, newView(func(cx *Cx) Element {
		if first.Get(cx) == 1 && !cx.w.rechecking {
			close(inRender)
			<-finish
		}
		return Div()
	}))
	other := headless(t, newView(func(cx *Cx) Element { return Text(fmt.Sprint(second.Get(cx))) }))
	done := make(chan struct{})
	go func() { h.Run(func(*App) { first.Set(1) }); close(done) }()
	<-inRender
	other.Run(func(*App) { second.Set(2) })
	close(finish)
	<-done
	noErrors(t, h)
	noErrors(t, other)
	foreign := headless(t, newView(func(cx *Cx) Element { return Text(fmt.Sprint(first.Get(cx))) }))
	if errs := foreign.Errors(); len(errs) != 1 || !strings.Contains(errs[0].Error(), "another application") {
		t.Fatalf("foreign reader errors = %v", errs)
	}
}

func TestValueClosedWindowLiveHeap(t *testing.T) {
	var value Value[int]
	h := headless(t, newView(func(cx *Cx) Element { return Text(fmt.Sprint(value.Get(cx))).ID("first") }))
	// Keep the application and a common reader alive while a second
	// window comes and goes. The weak pointer observes the actual runtime.
	var closed weak.Pointer[windowRuntime]
	h.Run(func(a *App) {
		v := newView(func(cx *Cx) Element { return Text(fmt.Sprint(value.Get(cx))).ID("second") })
		w := a.openHeadless(WindowOptions{}, v)
		closed = weak.Make(w)
	})
	h.Run(func(a *App) { value.Set(1) })
	if len(value.source.others) != 1 || h.w.presented.byID.get("first").text != "1" ||
		closed.Value().presented.byID.get("second").text != "1" {
		t.Fatal("shared Value did not update both windows")
	}
	h.Run(func(*App) { closed.Value().closeRuntime() })
	if len(value.source.others) != 0 {
		t.Fatal("closed window is still subscribed")
	}
	runtime.GC()
	if closed.Value() != nil {
		t.Fatal("closed window remains reachable on the live heap")
	}
	noErrors(t, h)
	runtime.KeepAlive(&value)
}

func TestValueVerificationDetectsMissedNotification(t *testing.T) {
	var value Value[int]
	child := newView(func(cx *Cx) Element { return Text(fmt.Sprint(value.Get(cx))).ID("value") })
	h := NewHeadless(newView(func(*Cx) Element { return Div().Child(Embed(child)) }), HeadlessOptions{verifyIncremental: true})
	defer h.Close()
	noErrors(t, h)
	old := h.w.presented
	h.Run(func(*App) {
		value.value, value.source.version = 1, 1 // simulate a missed push
		h.w.markDirty()
	})
	if errs := h.Errors(); len(errs) == 0 || !strings.Contains(errs[0].Error(), "obsolete Value version") || h.w.presented != old {
		t.Fatalf("missed notification escaped verification: %v", errs)
	}
}

func TestValueVerificationChecksPureDataWithoutVersionChange(t *testing.T) {
	type sample struct {
		reading [2]float32
		number  complex128
	}
	var value Value[sample]
	value.Set(sample{[2]float32{math.Float32frombits(0x7f800001), 1}, complex(math.NaN(), math.Copysign(0, -1))})
	h := NewHeadless(newView(func(cx *Cx) Element {
		s := value.Get(cx)
		return Text(fmt.Sprint(s.reading))
	}), HeadlessOptions{verifyIncremental: true})
	defer h.Close()
	h.Run(func(*App) { h.w.markDirty() })
	noErrors(t, h) // unchanged NaNs pass the snapshot check
	old := h.w.presented
	h.Run(func(*App) {
		// Simulate a broken Set that altered only the NaN's quiet bit,
		// missing both its version bump and its push.
		value.value.reading[0] = math.Float32frombits(0x7fc00001)
		h.w.markDirty()
	})
	if errs := h.Errors(); len(errs) == 0 || !strings.Contains(errs[0].Error(), "different Value data") || h.w.presented != old {
		t.Fatalf("pure data change escaped verification: %v", errs)
	}
}

func valueSubscriberCount(s *valueSource) int {
	n := len(s.others)
	if s.first != nil {
		n++
	}
	return n
}

type valueGroupComponent struct {
	ComponentBase
	gate Value[bool]
	row  *Value[int]
}

func (c *valueGroupComponent) Build(cx *Cx) Element {
	c.gate.Get(cx)
	return Div().Column().Child(valueGroupList("left", c.row)).
		Child(valueGroupUncached{&ComponentBase{}, c.row})
}

type valueGroupUncached struct {
	*ComponentBase
	row *Value[int]
}

func (c valueGroupUncached) Build(cx *Cx) Element { return Text(fmt.Sprint(c.row.Get(cx))) }

func valueGroupList(id string, row *Value[int]) Element {
	return List(id, Slice([]string{"item"}, func(s string) string { return s }),
		func(cx *Cx, _ string, _ int) Element { return Text(fmt.Sprint(row.Get(cx))).ID("text") }).RowHeight(20).Height(40)
}

func TestValueRowsBelongToEnclosingBuild(t *testing.T) {
	var row Value[int]
	var show Value[bool]
	show.Set(true)
	left := &valueGroupComponent{row: &row}
	right := newView(func(*Cx) Element { return valueGroupList("right", &row) })
	root := newView(func(cx *Cx) Element {
		d := Div().Column()
		if show.Get(cx) {
			d.Child(left)
		}
		return d.Child(Embed(right))
	})
	h := headless(t, root)
	noErrors(t, h)
	keys := h.w.values.rows
	if len(keys) != 2 || keys[valueReaderKey{root, left, valueRows}] == nil ||
		keys[valueReaderKey{right, nil, valueRows}] == nil || valueSubscriberCount(&row.source) != 2 {
		t.Fatalf("row readers did not follow the two enclosing builds: %v", keys)
	}
	h.Run(func(*App) { row.Set(4) })
	for _, id := range []string{"left/item/text", "right/item/text"} {
		if got := h.w.presented.byID.get(id); got == nil || got.text != "4" {
			t.Fatalf("missing row update for %q", id)
		}
	}
	h.Run(func(*App) { show.Set(false) })
	if len(keys) != 1 || keys[valueReaderKey{right, nil, valueRows}] == nil || valueSubscriberCount(&row.source) != 1 {
		t.Fatalf("removed row build is still subscribed: %v", keys)
	}
	noErrors(t, h)
}

func TestValueCanvasReadersFollowVisibleSlotsAtCommit(t *testing.T) {
	var mode, color Value[int]
	root := newView(func(cx *Cx) Element {
		m := mode.Get(cx)
		canvas := func(id string) *DivElement {
			return Canvas(func(p *Painter) {
				p.FillRect(0, 0, float32(1+color.Get(p)), 1, RGB(0))
				if m == 1 {
					panic("failed paint")
				}
			}).ID(id).Size(20)
		}
		d := Div().Column()
		if m != 3 {
			d.Child(canvas("left").Hidden(m == 1 || m == 2))
		}
		return d.Child(canvas("right"))
	})
	h := headless(t, root)
	noErrors(t, h)
	keys, old := h.w.values.canvases, h.w.presented
	left := valueReaderKey{target: old.byID.get("left").slot, phase: valuePaint}
	right := valueReaderKey{target: old.byID.get("right").slot, phase: valuePaint}
	if len(keys) != 2 || keys[left] == nil || keys[right] == nil || valueSubscriberCount(&color.source) != 2 {
		t.Fatalf("canvases did not subscribe as individual slots: %v", keys)
	}
	h.Run(func(*App) { mode.Set(1) })
	if h.w.presented != old || len(h.Errors()) != 1 || keys[left] == nil || valueSubscriberCount(&color.source) != 2 {
		t.Fatalf("failed paint replaced a previously visible slot's reads: %v", h.Errors())
	}
	h.Run(func(*App) { mode.Set(2) })
	if len(keys) != 1 || keys[right] == nil || valueSubscriberCount(&color.source) != 1 {
		t.Fatalf("hidden canvas retained its reader: %v", keys)
	}
	h.Run(func(*App) { mode.Set(0) })
	if len(keys) != 2 || keys[left] == nil || valueSubscriberCount(&color.source) != 2 {
		t.Fatalf("shown canvas did not resubscribe: %v", keys)
	}
	h.Run(func(*App) { mode.Set(3) })
	if len(keys) != 1 || keys[right] == nil || valueSubscriberCount(&color.source) != 1 {
		t.Fatalf("removed canvas retained its reader: %v", keys)
	}
	h.Run(func(*App) { color.Set(1) })
	if !h.w.presented.repainted {
		t.Fatal("remaining canvas did not repaint")
	}
}

func TestValueBuildReadPromotionIsTransactional(t *testing.T) {
	var pulse, source, diagnostic Value[int]
	mode := 0
	child := &boundaryCallback{build: func(cx *Cx) Element {
		if cx.w.rechecking {
			diagnostic.Get(cx)
		}
		if mode == 1 || mode == 2 {
			source.Get(cx)
		}
		if mode == 1 {
			return Div().Child(Text("a").ID("dup"), Text("b").ID("dup"))
		}
		return Div()
	}}
	owner := newView(func(cx *Cx) Element {
		pulse.Get(cx)
		if mode == 4 {
			return Div()
		}
		return Div().Child(child)
	})
	h := NewHeadless(owner, HeadlessOptions{verifyIncremental: true, verifyNotify: true})
	defer h.Close()
	update := func(m int) { h.Run(func(*App) { mode = m; pulse.Set(m) }) }
	promoted := func() bool { return h.w.componentReadsValue(owner, child) }
	noErrors(t, h)
	if promoted() || diagnostic.source.app.Load() != nil {
		t.Fatal("diagnostic read promoted a component")
	}
	before := h.w.presented
	update(1)
	if len(h.Errors()) != 1 || h.w.presented != before || promoted() || valueSubscriberCount(&source.source) != 0 {
		t.Fatalf("failed first read changed committed ownership: %v", h.Errors())
	}
	update(2)
	if !promoted() || valueSubscriberCount(&source.source) != 1 {
		t.Fatal("successful first read did not promote")
	}
	update(3)
	if !promoted() || valueSubscriberCount(&source.source) != 0 {
		t.Fatal("empty reads discarded promotion or retained an old edge")
	}
	update(4)
	if promoted() {
		t.Fatal("component removal retained its promotion")
	}
}

func TestValueBuildFirstReadSurvivesRelayout(t *testing.T) {
	var source Value[int]
	read := true
	child := &boundaryCallback{build: func(cx *Cx) Element {
		if read {
			source.Get(cx)
		}
		return Div()
	}}
	root := newView(func(*Cx) Element {
		sized := Div().ID("sized").Size(20).OnSizeChange(func(cx *Cx, _ Size) {
			if read {
				read = false
				cx.Notify()
			}
		})
		return Div().Column().Child(child, sized)
	})
	h := headless(t, root)
	noErrors(t, h)
	if read || valueSubscriberCount(&source.source) != 0 || !h.w.componentReadsValue(root, child) {
		t.Fatal("the final pass must drop the subscription and keep the first pass's promotion")
	}
}
