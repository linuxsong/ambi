package ui

import (
	"fmt"
	"math"
	"math/rand"
	"runtime"
	"strings"
	"testing"
	"unsafe"
	"weak"
)

func TestKeySelectorStructureSizes(t *testing.T) {
	want := unsafe.Sizeof(struct {
		source  *valueSource
		dep     *any
		version uint64
		slot    int
	}{})
	if got := unsafe.Sizeof(valueRead{}); got != want {
		t.Fatalf("valueRead grew: got %d bytes, want %d", got, want)
	}
	if got := unsafe.Sizeof(valueRead{}); unsafe.Sizeof(uintptr(0)) == 8 && got != 32 {
		t.Fatalf("valueRead size on 64-bit: got %d bytes, want 32", got)
	}
	t.Logf("valueRead=%d SelectedKey[int]=%d KeySelector[int]=%d selectorKeyEntry[int]=%d selectorAnchor=%d valueSource=%d derivedNode=%d",
		unsafe.Sizeof(valueRead{}), unsafe.Sizeof(SelectedKey[int]{}),
		unsafe.Sizeof(KeySelector[int]{}), unsafe.Sizeof(selectorKeyEntry[int]{}),
		unsafe.Sizeof(selectorAnchor{}), unsafe.Sizeof(valueSource{}), unsafe.Sizeof(derivedNode{}))
}

type keySelectorRow[K comparable] struct {
	ComponentBase
	id       string
	key      K
	selector *KeySelector[K]
	builds   int
}

func (r *keySelectorRow[K]) Build(cx *Cx) Element {
	r.builds++
	return Text(fmt.Sprint(r.selector.IsSelected(cx, r.key))).ID(r.id)
}

func keySelectorRoot[K comparable](rows []*keySelectorRow[K]) View {
	return newView(func(*Cx) Element {
		col := Div().Column()
		for _, row := range rows {
			col.Child(row)
		}
		return col
	})
}

func assertKeySelectorRowText(t *testing.T, w *windowRuntime, id string, expected bool) {
	t.Helper()
	n := w.presented.byID.get(id)
	if n == nil || n.text != fmt.Sprint(expected) {
		t.Fatalf("row %q = %v, want %v", id, n, expected)
	}
}

func mustSelectKey[K comparable](t *testing.T, target *Value[SelectedKey[K]], key K) {
	t.Helper()
	next, err := NewSelectedKey(key)
	if err != nil {
		t.Fatalf("NewSelectedKey(%v) failed: %v", key, err)
	}
	target.Set(next)
}

func TestKeySelectorSelectedKeyAndInvalidKeys(t *testing.T) {
	var emptyInt SelectedKey[int]
	if k, ok := emptyInt.Key(); ok || k != 0 {
		t.Fatalf("zero SelectedKey[int].Key() = (%v, %v), want (0, false)", k, ok)
	}
	var emptyStr SelectedKey[string]
	if k, ok := emptyStr.Key(); ok || k != "" {
		t.Fatalf("zero SelectedKey[string].Key() = (%q, %v), want (\"\", false)", k, ok)
	}
	zeroInt, err := NewSelectedKey(0)
	if err != nil {
		t.Fatalf("NewSelectedKey(0) error: %v", err)
	}
	if k, ok := zeroInt.Key(); !ok || k != 0 {
		t.Fatalf("zeroInt.Key() = (%v, %v), want (0, true)", k, ok)
	}
	zeroStr, err := NewSelectedKey("")
	if err != nil {
		t.Fatalf("NewSelectedKey(\"\") error: %v", err)
	}
	if k, ok := zeroStr.Key(); !ok || k != "" {
		t.Fatalf("zeroStr.Key() = (%q, %v), want (\"\", true)", k, ok)
	}
	nilIface, err := NewSelectedKey[any](nil)
	if err != nil {
		t.Fatalf("NewSelectedKey[any](nil) error: %v", err)
	}
	if k, ok := nilIface.Key(); !ok || k != nil {
		t.Fatalf("nilIface.Key() = (%v, %v), want (<nil>, true)", k, ok)
	}

	type nanStruct struct {
		id string
		f  float64
	}
	type ifaceStruct struct {
		id string
		v  any
	}
	for _, bad := range []func() error{
		func() error { _, err := NewSelectedKey(math.NaN()); return err },
		func() error { _, err := NewSelectedKey(nanStruct{"a", math.NaN()}); return err },
		func() error { _, err := NewSelectedKey([1]float64{math.NaN()}); return err },
		func() error { _, err := NewSelectedKey[any]([]int{1}); return err },
		func() error { _, err := NewSelectedKey(ifaceStruct{"a", []int{1}}); return err },
		func() error { _, err := NewSelectedKey([1]any{[]int{1}}); return err },
		func() error { _, err := NewSelectedKey(ifaceStruct{"a", math.NaN()}); return err },
	} {
		if err := bad(); err == nil {
			t.Fatal("expected error for invalid key")
		}
	}

	expectPanic := func(name, substr string, fn func()) {
		t.Helper()
		defer func() {
			r := recover()
			if r == nil || !strings.Contains(fmt.Sprint(r), substr) {
				t.Fatalf("%s: got panic %v, want substring %q", name, r, substr)
			}
		}()
		fn()
	}

	expectPanic("NewKeySelector(nil)", "requires a source", func() {
		NewKeySelector[int](nil)
	})
	var nilSel *KeySelector[int]
	expectPanic("nil IsSelected", "requires NewKeySelector", func() {
		nilSel.IsSelected(nil, 0)
	})
	var zeroSel KeySelector[int]
	expectPanic("zero IsSelected", "requires NewKeySelector", func() {
		zeroSel.IsSelected(nil, 0)
	})

	var fSelected Value[SelectedKey[float64]]
	fs := NewKeySelector(&fSelected)
	expectPanic("NaN IsSelected", "equal itself", func() {
		fs.IsSelected(nil, math.NaN())
	})
	var anySelected Value[SelectedKey[any]]
	as := NewKeySelector(&anySelected)
	expectPanic("slice IsSelected", "comparable at runtime", func() {
		as.IsSelected(nil, []int{1})
	})
	type anyBox struct{ v any }
	var boxSelected Value[SelectedKey[anyBox]]
	bs := NewKeySelector(&boxSelected)
	expectPanic("uncomparable struct field IsSelected", "comparable at runtime", func() {
		bs.IsSelected(nil, anyBox{v: []int{1}})
	})
	expectPanic("NaN struct field IsSelected", "equal itself", func() {
		bs.IsSelected(nil, anyBox{v: math.NaN()})
	})

	// Signed zeros (+0.0 / -0.0) act as the same key without spurious frames.
	var signedZero Value[SelectedKey[float64]]
	signedZero.Set(mustSelectedKeyValue(t, math.Copysign(0, 1)))
	szs := NewKeySelector(&signedZero)
	hZero := headless(t, newView(func(cx *Cx) Element {
		return Text(fmt.Sprint(szs.IsSelected(cx, math.Copysign(0, -1)))).ID("zero")
	}))
	assertDerivedText(t, hZero.w, "zero", "true")
	beforeZero := hZero.w.presented
	hZero.Run(func(*App) {
		signedZero.Set(mustSelectedKeyValue(t, math.Copysign(0, -1)))
	})
	if hZero.w.presented != beforeZero {
		t.Fatal("writing -0.0 when +0.0 was selected presented an extra frame")
	}
	noErrors(t, hZero)

	// Invalid query keys in Build, Canvas, and downstream Derived fail before subscribing and recover on fix.
	var badKeyMode Value[bool]
	var validSource Value[SelectedKey[any]]
	validSource.Set(mustSelectedKeyValue[any](t, "ok"))
	selAny := NewKeySelector(&validSource)
	hBuild := headless(t, newView(func(cx *Cx) Element {
		if badKeyMode.Get(cx) {
			return Text(fmt.Sprint(selAny.IsSelected(cx, []int{1}))).ID("item")
		}
		return Text(fmt.Sprint(selAny.IsSelected(cx, "ok"))).ID("item")
	}))
	assertDerivedText(t, hBuild.w, "item", "true")
	beforeBuild := hBuild.w.presented
	hBuild.Run(func(*App) { badKeyMode.Set(true) })
	if hBuild.w.presented != beforeBuild || len(hBuild.Errors()) == 0 {
		t.Fatal("invalid key in Build did not roll back frame")
	}
	if len(selAny.entries) != 1 || selAny.entries["ok"] == nil {
		t.Fatalf("invalid key polluted selector entries: %v", selAny.entries)
	}
	errsCount := len(hBuild.Errors())
	hBuild.Run(func(*App) { badKeyMode.Set(false) })
	assertDerivedText(t, hBuild.w, "item", "true")
	if len(hBuild.Errors()) != errsCount {
		t.Fatalf("unexpected error during recovery: %v", hBuild.Errors())
	}

	// Invalid key in Canvas paint rolls back and preserves old frame.
	var canvasBad Value[bool]
	var canvasSel Value[SelectedKey[float64]]
	canvasSel.Set(mustSelectedKeyValue(t, 1.0))
	cs := NewKeySelector(&canvasSel)
	hCanvas := headless(t, newView(func(cx *Cx) Element {
		bad := canvasBad.Get(cx)
		return Canvas(func(p *Painter) {
			k := 1.0
			if bad {
				k = math.NaN()
			}
			c := RGB(0)
			if cs.IsSelected(p, k) {
				c = RGB(0xff0000)
			}
			p.FillRect(0, 0, 10, 10, c)
		}).Size(10)
	}))
	beforeCanvas := hCanvas.w.presented
	hCanvas.Run(func(*App) { canvasBad.Set(true) })
	if hCanvas.w.presented != beforeCanvas || len(hCanvas.Errors()) == 0 {
		t.Fatal("invalid key in Canvas did not roll back")
	}
	if len(cs.entries) != 1 || cs.entries[1.0] == nil {
		t.Fatalf("invalid Canvas key polluted entries: %v", cs.entries)
	}
	hCanvas.Run(func(*App) { canvasBad.Set(false) })
	noErrorsAfter := len(hCanvas.Errors())
	hCanvas.Run(func(*App) { canvasSel.Set(SelectedKey[float64]{}) })
	if len(hCanvas.Errors()) != noErrorsAfter {
		t.Fatalf("Canvas did not recover after valid key: %v", hCanvas.Errors())
	}

	// Invalid key returned from a custom Source does not register subscriptions.
	brokenSrc := Derive(func(ReadContext) SelectedKey[float64] {
		return SelectedKey[float64]{key: math.NaN(), present: true}
	})
	brokenSel := NewKeySelector(brokenSrc)
	hBroken := headless(t, newView(func(cx *Cx) Element {
		return Text(fmt.Sprint(brokenSel.IsSelected(cx, 0)))
	}))
	if len(hBroken.Errors()) == 0 || brokenSel.entries != nil || brokenSel.windows != nil {
		t.Fatalf("invalid selection from source left subscriptions: errs=%v entries=%v", hBroken.Errors(), brokenSel.entries)
	}

	// Invalid key in downstream Derived triggers recovery on fix.
	var dKey Value[float64]
	var dSel Value[SelectedKey[float64]]
	dSelSource := NewKeySelector(&dSel)
	d := Derive(func(at ReadContext) bool {
		return dSelSource.IsSelected(at, dKey.Get(at))
	})
	hDerived := headless(t, newView(func(cx *Cx) Element {
		return Text(fmt.Sprint(d.Get(cx))).ID("d")
	}))
	assertDerivedText(t, hDerived.w, "d", "false")
	beforeD := hDerived.w.presented
	hDerived.Run(func(*App) { dKey.Set(math.NaN()) })
	if hDerived.w.presented != beforeD || len(hDerived.Errors()) == 0 {
		t.Fatal("invalid key in downstream Derived did not preserve frame")
	}
	hDerived.Run(func(*App) { dKey.Set(1.0); mustSelectKey(t, &dSel, 1.0) })
	assertDerivedText(t, hDerived.w, "d", "true")
}

func mustSelectedKeyValue[K comparable](t *testing.T, key K) SelectedKey[K] {
	t.Helper()
	v, err := NewSelectedKey(key)
	if err != nil {
		t.Fatalf("NewSelectedKey(%v): %v", key, err)
	}
	return v
}

func TestKeySelectorEmptyAndStateTransitions(t *testing.T) {
	t.Setenv("AMBI_VERIFY_INCREMENTAL", "")
	t.Setenv("AMBI_VERIFY_NOTIFY", "")

	// String keys including "" (zero value) vs empty SelectedKey[string]{}.
	var selected Value[SelectedKey[string]]
	s := NewKeySelector(&selected)
	keys := []string{"", "alpha", "beta"}
	rows := make([]*keySelectorRow[string], len(keys))
	for i, k := range keys {
		rows[i] = &keySelectorRow[string]{id: fmt.Sprint("row-", i), key: k, selector: s}
	}
	h := headless(t, keySelectorRoot(rows))
	noErrors(t, h)
	for i := range rows {
		assertKeySelectorRowText(t, h.w, rows[i].id, false)
	}
	if len(s.entries) != 3 || len(s.windows) != 1 || valueSubscriberCount(&selected.source) != 1 {
		t.Fatalf("empty initial state failed to subscribe valid keys: entries=%d windows=%d upstream=%d",
			len(s.entries), len(s.windows), valueSubscriberCount(&selected.source))
	}

	// Repeated clear on already empty selection presents no frame.
	initial := h.w.presented
	h.Run(func(*App) { selected.Set(SelectedKey[string]{}) })
	if h.w.presented != initial {
		t.Fatal("redundant clear presented a frame")
	}

	// Round-trip empty -> "" -> empty in one frame presents no frame.
	h.Run(func(*App) {
		mustSelectKey(t, &selected, "")
		selected.Set(SelectedKey[string]{})
	})
	if h.w.presented != initial {
		t.Fatal("round-trip empty->\"\"->empty presented a frame")
	}

	// Empty -> "" selects only the empty-string row (1 rebuild).
	var buildsBefore [3]int
	for i, r := range rows {
		buildsBefore[i] = r.builds
	}
	h.Run(func(*App) { mustSelectKey(t, &selected, "") })
	assertKeySelectorRowText(t, h.w, "row-0", true)
	assertKeySelectorRowText(t, h.w, "row-1", false)
	assertKeySelectorRowText(t, h.w, "row-2", false)
	if rows[0].builds-buildsBefore[0] != 1 || rows[1].builds != buildsBefore[1] || rows[2].builds != buildsBefore[2] {
		t.Fatalf("empty->\"\" built unexpected rows: %d %d %d",
			rows[0].builds-buildsBefore[0], rows[1].builds-buildsBefore[1], rows[2].builds-buildsBefore[2])
	}

	// Same-key write presents no frame; round-trip "" -> "alpha" -> "" presents no frame.
	afterZero := h.w.presented
	h.Run(func(*App) { mustSelectKey(t, &selected, "") })
	h.Run(func(*App) {
		mustSelectKey(t, &selected, "alpha")
		mustSelectKey(t, &selected, "")
	})
	h.Run(func(*App) { selected.Update(func(*SelectedKey[string]) {}) })
	if h.w.presented != afterZero {
		t.Fatal("same-state or round-trip writes presented a frame")
	}

	// Switch "" -> "alpha" rebuilds exactly row 0 and row 1.
	for i, r := range rows {
		buildsBefore[i] = r.builds
	}
	h.Run(func(*App) { mustSelectKey(t, &selected, "alpha") })
	assertKeySelectorRowText(t, h.w, "row-0", false)
	assertKeySelectorRowText(t, h.w, "row-1", true)
	assertKeySelectorRowText(t, h.w, "row-2", false)
	if rows[0].builds-buildsBefore[0] != 1 || rows[1].builds-buildsBefore[1] != 1 || rows[2].builds != buildsBefore[2] {
		t.Fatalf("switch built unexpected rows: %d %d %d",
			rows[0].builds-buildsBefore[0], rows[1].builds-buildsBefore[1], rows[2].builds-buildsBefore[2])
	}

	// Selecting an unread key clears row 1 without registering the unread key.
	h.Run(func(*App) { mustSelectKey(t, &selected, "unread") })
	for i := range rows {
		assertKeySelectorRowText(t, h.w, rows[i].id, false)
	}
	if s.entries["unread"] != nil {
		t.Fatal("unread selected key created an entry")
	}
	beforeUnread := h.w.presented
	h.Run(func(*App) { mustSelectKey(t, &selected, "unread-2") })
	if h.w.presented != beforeUnread {
		t.Fatal("moving between unread keys presented a frame")
	}

	// Select "beta" then clear to empty: only "beta" rebuilds on clear.
	h.Run(func(*App) { mustSelectKey(t, &selected, "beta") })
	assertKeySelectorRowText(t, h.w, "row-2", true)
	for i, r := range rows {
		buildsBefore[i] = r.builds
	}
	h.Run(func(*App) { selected.Set(SelectedKey[string]{}) })
	assertKeySelectorRowText(t, h.w, "row-2", false)
	if rows[0].builds != buildsBefore[0] || rows[1].builds != buildsBefore[1] || rows[2].builds-buildsBefore[2] != 1 {
		t.Fatalf("clear built unexpected rows: %d %d %d",
			rows[0].builds-buildsBefore[0], rows[1].builds-buildsBefore[1], rows[2].builds-buildsBefore[2])
	}
	noErrors(t, h)
}

func TestKeySelectorLifecycleAndErrors(t *testing.T) {
	// 1. Removed reader unsubscribes completely and ignores writes.
	var selected Value[SelectedKey[int]]
	mustSelectKey(t, &selected, 0)
	var show Value[bool]
	show.Set(true)
	s := NewKeySelector(&selected)
	row := &keySelectorRow[int]{id: "row-0", key: 0, selector: s}
	h := headless(t, newView(func(cx *Cx) Element {
		if show.Get(cx) {
			return Div().Child(row)
		}
		return Div()
	}))
	assertKeySelectorRowText(t, h.w, "row-0", true)
	h.Run(func(*App) { show.Set(false) })
	if len(s.entries) != 0 || len(s.windows) != 0 || s.node.source.hasReaders() || selected.source.hasReaders() {
		t.Fatalf("removed reader retained dependencies: entries=%d windows=%d", len(s.entries), len(s.windows))
	}
	before := h.w.presented
	h.Run(func(*App) { mustSelectKey(t, &selected, 4) })
	if h.w.presented != before {
		t.Fatal("unused selector scheduled a frame")
	}
	h.Run(func(*App) { show.Set(true) })
	assertKeySelectorRowText(t, h.w, "row-0", false)
	h.Run(func(*App) { mustSelectKey(t, &selected, 0) })
	assertKeySelectorRowText(t, h.w, "row-0", true)
	noErrors(t, h)

	// 2. Multiple windows, one fails while another commits, then closes and GC collects windows.
	var second *windowRuntime
	var broken Value[bool]
	var multiSel Value[SelectedKey[int]]
	multiSel.Set(mustSelectedKeyValue(t, 0))
	ms := NewKeySelector(&multiSel)
	hMulti := headless(t, newView(func(cx *Cx) Element {
		val := ms.IsSelected(cx, 0)
		if broken.Get(cx) {
			return Div().Child(Text("x").ID("dup"), Text("y").ID("dup"))
		}
		return Text(fmt.Sprint(val)).ID("first")
	}))
	hMulti.Run(func(a *App) {
		second = a.openHeadless(WindowOptions{}, newView(func(cx *Cx) Element {
			return Text(fmt.Sprint(ms.IsSelected(cx, 1))).ID("second")
		}))
	})
	firstBefore := hMulti.w.presented
	hMulti.Run(func(*App) { broken.Set(true); mustSelectKey(t, &multiSel, 1) })
	if hMulti.w.presented != firstBefore || len(hMulti.Errors()) == 0 {
		t.Fatalf("first window failed to roll back: %v", hMulti.Errors())
	}
	assertDerivedText(t, second, "second", "true")
	if len(ms.entries) != 2 || len(ms.windows) != 2 || valueSubscriberCount(&multiSel.source) != 1 {
		t.Fatalf("failure damaged shared subscriptions: entries=%v windows=%d", ms.entries, len(ms.windows))
	}
	errsBefore := len(hMulti.Errors())
	hMulti.Run(func(*App) { broken.Set(false) })
	assertDerivedText(t, hMulti.w, "first", "false")
	assertDerivedText(t, second, "second", "true")
	if len(hMulti.Errors()) != errsBefore {
		t.Fatalf("retry produced errors: %v", hMulti.Errors())
	}
	secondWeak := weak.Make(second)
	hMulti.Run(func(*App) {
		mustSelectKey(t, &multiSel, 0)
		second.closeRuntime()
		second = nil
	})
	assertDerivedText(t, hMulti.w, "first", "true")
	if len(ms.windows) != 1 || ms.entries[1] != nil {
		t.Fatal("closing during stabilization left window or key registered")
	}
	domain := hMulti.w.app.values
	var firstWeak weak.Pointer[windowRuntime]
	hMulti.Run(func(*App) { firstWeak = weak.Make(hMulti.w); hMulti.w.closeRuntime(); hMulti.w = nil })
	if ms.entries != nil || ms.windows != nil || domain.hasPendingDerived() ||
		ms.node.source.hasReaders() || multiSel.source.hasReaders() {
		t.Fatal("last closed window retained dependencies")
	}
	runtime.GC()
	if firstWeak.Value() != nil || secondWeak.Value() != nil {
		t.Fatal("long-lived selector or source retained closed windows")
	}
	runtime.KeepAlive(ms)
	runtime.KeepAlive(&multiSel)

	// 3. Initial failed frame does not retain window.
	var failSel Value[SelectedKey[int]]
	fs := NewKeySelector(&failSel)
	hFail := NewHeadless(newView(func(cx *Cx) Element {
		fs.IsSelected(cx, 12)
		return Div().Child(Text("x").ID("duplicate"), Text("y").ID("duplicate"))
	}), HeadlessOptions{})
	defer hFail.Close()
	if len(hFail.Errors()) == 0 || len(fs.entries) != 0 || len(fs.windows) != 0 || fs.node.source.hasReaders() || failSel.source.hasReaders() {
		t.Fatalf("failed first frame committed selector dependencies: %v", hFail.Errors())
	}
	var failWeak weak.Pointer[windowRuntime]
	hFail.Run(func(*App) { failWeak = weak.Make(hFail.w); hFail.w.closeRuntime(); hFail.w = nil })
	runtime.GC()
	if failWeak.Value() != nil {
		t.Fatal("failed first read retained a closed window")
	}
	runtime.KeepAlive(fs)
	runtime.KeepAlive(&failSel)

	// 4. Same-key handoff and shared-key reader replacement.
	var handoffSel Value[SelectedKey[int]]
	handoffSel.Set(mustSelectedKeyValue(t, 0))
	var swap Value[bool]
	hs := NewKeySelector(&handoffSel)
	makeRow := func(id string) View {
		return newView(func(cx *Cx) Element { return Text(fmt.Sprint(hs.IsSelected(cx, 0))).ID(id) })
	}
	beforeV, afterV := makeRow("before"), makeRow("after")
	hHandoff := headless(t, newView(func(cx *Cx) Element {
		if swap.Get(cx) {
			return Div().Child(Embed(afterV))
		}
		return Div().Child(Embed(beforeV))
	}))
	entry, anchor := hs.entries[0], hs.windows[hHandoff.w]
	hHandoff.Run(func(*App) { swap.Set(true) })
	noErrors(t, hHandoff)
	if hs.entries[0] != entry || hs.windows[hHandoff.w] != anchor {
		t.Fatal("same-key handoff replaced entry or window anchor")
	}
	if entry.staged != 0 || anchor.staged != 0 || anchor.active != 1 || valueSubscriberCount(&handoffSel.source) != 1 {
		t.Fatal("handoff retained staged refs or altered upstream subscription")
	}
	hHandoff.Run(func(*App) { mustSelectKey(t, &handoffSel, 1) })
	assertDerivedText(t, hHandoff.w, "after", "false")
	noErrors(t, hHandoff)

	// 5. Repeated key read deduplication and shared key across two views.
	var sharedSel Value[SelectedKey[int]]
	sharedSel.Set(mustSelectedKeyValue(t, 0))
	var showFirst Value[bool]
	showFirst.Set(true)
	ss := NewKeySelector(&sharedSel)
	v1 := newView(func(cx *Cx) Element {
		a, b := ss.IsSelected(cx, 0), ss.IsSelected(cx, 0)
		return Text(fmt.Sprintf("%t:%t", a, b)).ID("first")
	})
	v2 := newView(func(cx *Cx) Element { return Text(fmt.Sprint(ss.IsSelected(cx, 0))).ID("second") })
	hShared := headless(t, newView(func(cx *Cx) Element {
		if showFirst.Get(cx) {
			return Div().Child(Embed(v1), Embed(v2))
		}
		return Div().Child(Embed(v2))
	}))
	if len(ss.entries) != 1 || valueSubscriberCount(&ss.entries[0].source) != 2 {
		t.Fatalf("shared or repeated key subscribed incorrectly: entries=%d subs=%d",
			len(ss.entries), valueSubscriberCount(&ss.entries[0].source))
	}
	hShared.Run(func(*App) { showFirst.Set(false) })
	if len(ss.entries) != 1 || valueSubscriberCount(&ss.entries[0].source) != 1 || len(ss.windows) != 1 {
		t.Fatal("removing one reader broke shared-key bookkeeping")
	}
	hShared.Run(func(*App) { mustSelectKey(t, &sharedSel, 1) })
	assertDerivedText(t, hShared.w, "second", "false")
	noErrors(t, hShared)

	// 6. Successful key swap on a single reader.
	var dynKey Value[int]
	var swapAuth Value[SelectedKey[int]]
	swapAuth.Set(mustSelectedKeyValue(t, 0))
	sws := NewKeySelector(&swapAuth)
	hSwap := headless(t, newView(func(cx *Cx) Element {
		return Text(fmt.Sprint(sws.IsSelected(cx, dynKey.Get(cx)))).ID("res")
	}))
	assertDerivedText(t, hSwap.w, "res", "true")
	hSwap.Run(func(*App) { dynKey.Set(1) })
	assertDerivedText(t, hSwap.w, "res", "false")
	if sws.entries[0] != nil || sws.entries[1] == nil {
		t.Fatal("key swap did not release old key entry")
	}
	hSwap.Run(func(*App) { mustSelectKey(t, &swapAuth, 1) })
	assertDerivedText(t, hSwap.w, "res", "true")
	noErrors(t, hSwap)

	// 7. Derived and custom ReadSource[SelectedKey[K]] with dynamic dependency switching + error recovery.
	var useAlt, brokenSrc Value[bool]
	var primary, alt Value[SelectedKey[int]]
	primary.Set(mustSelectedKeyValue(t, 0))
	alt.Set(mustSelectedKeyValue(t, 1))
	customSrc := customKeySource[int]{fn: func(at ReadContext) SelectedKey[int] {
		if brokenSrc.Get(at) {
			panic("upstream selector failure")
		}
		if useAlt.Get(at) {
			return alt.Get(at)
		}
		return primary.Get(at)
	}}
	cs := NewKeySelector[int](customSrc)
	hCustom := headless(t, newView(func(cx *Cx) Element {
		return Text(fmt.Sprint(cs.IsSelected(cx, 0))).ID("w0")
	}))
	var w2 *windowRuntime
	hCustom.Run(func(a *App) {
		w2 = a.openHeadless(WindowOptions{}, newView(func(cx *Cx) Element {
			return Text(fmt.Sprint(cs.IsSelected(cx, 1))).ID("w1")
		}))
	})
	assertDerivedText(t, hCustom.w, "w0", "true")
	assertDerivedText(t, w2, "w1", "false")
	hCustom.Run(func(*App) { useAlt.Set(true) })
	assertDerivedText(t, hCustom.w, "w0", "false")
	assertDerivedText(t, w2, "w1", "true")
	// Writing primary after switching to alt must not trigger any rebuild.
	beforeAlt := hCustom.w.presented
	hCustom.Run(func(*App) { mustSelectKey(t, &primary, 99) })
	if hCustom.w.presented != beforeAlt {
		t.Fatal("stale upstream dependency triggered frame after edge switch")
	}
	// Upstream panic reports across both windows and recovers on fix.
	w1Frame, w2Frame := hCustom.w.presented, w2.presented
	hCustom.Run(func(*App) { brokenSrc.Set(true) })
	if hCustom.w.presented != w1Frame || w2.presented != w2Frame || len(hCustom.Errors()) < 2 {
		t.Fatalf("upstream failure did not reach both windows: %v", hCustom.Errors())
	}
	errCnt := len(hCustom.Errors())
	hCustom.Run(func(*App) { brokenSrc.Set(false); mustSelectKey(t, &alt, 0) })
	assertDerivedText(t, hCustom.w, "w0", "true")
	assertDerivedText(t, w2, "w1", "false")
	if len(hCustom.Errors()) != errCnt {
		t.Fatalf("upstream recovery reported errors: %v", hCustom.Errors())
	}

	// 8. Event handler untracked read sees current authority without subscribing.
	var evSel Value[SelectedKey[int]]
	es := NewKeySelector(&evSel)
	hEv := headless(t, newView(func(*Cx) Element { return Text("ev") }))
	var emptyGot, hitGot, missGot bool
	hEv.Run(func(*App) {
		cx := &Cx{w: hEv.w}
		emptyGot = es.IsSelected(cx, 0)
		mustSelectKey(t, &evSel, 1)
		hitGot, missGot = es.IsSelected(cx, 1), es.IsSelected(cx, 0)
	})
	if emptyGot || !hitGot || missGot {
		t.Fatalf("event read mismatch: empty=%v hit=%v miss=%v", emptyGot, hitGot, missGot)
	}
	if es.entries != nil || es.windows != nil || evSel.source.hasReaders() {
		t.Fatal("untracked read retained subscriptions")
	}
	noErrors(t, hEv)
}

type customKeySource[K comparable] struct {
	fn func(ReadContext) SelectedKey[K]
}

func (c customKeySource[K]) Get(at ReadContext) SelectedKey[K]       { return c.fn(at) }
func (c customKeySource[K]) readSource(at FrameClock) SelectedKey[K] { return c.fn(at) }

func TestKeySelectorRandomMoves(t *testing.T) {
	const rows = 40
	for _, seed := range []int64{1, 7, 42} {
		t.Run(fmt.Sprint(seed), func(t *testing.T) {
			var selected Value[SelectedKey[int]]
			selector := NewKeySelector(&selected)
			rowComps := make([]*keySelectorRow[int], rows)
			for i := range rows {
				rowComps[i] = &keySelectorRow[int]{id: fmt.Sprint("r", i), key: i, selector: selector}
			}
			h := headless(t, keySelectorRoot(rowComps))
			rng := rand.New(rand.NewSource(seed))
			var auth SelectedKey[int] // starts empty
			for move := range 128 {
				var next SelectedKey[int]
				if rng.Intn(5) != 0 { // include empty state (~20%) and zero key (i == 0)
					next = mustSelectedKeyValue(t, rng.Intn(rows))
				}
				roundTrip := rng.Intn(4) == 0
				before := h.w.presented
				h.Run(func(*App) {
					selected.Set(next)
					if roundTrip {
						selected.Set(auth)
					}
				})
				if roundTrip {
					if h.w.presented != before {
						t.Fatalf("seed=%d move=%d, a round trip presented a frame", seed, move)
					}
				} else {
					auth = next
				}
				noErrors(t, h)
				authKey, authPresent := auth.Key()
				for i := range rows {
					want := authPresent && authKey == i
					n := h.w.presented.byID.get(fmt.Sprint("r", i))
					if n == nil || n.text != fmt.Sprint(want) {
						t.Fatalf("seed=%d move=%d auth=(%d,%v), stale row %d", seed, move, authKey, authPresent, i)
					}
				}
			}
		})
	}
}
