package ui

import (
	"cmp"
	"fmt"
	"math"
	"reflect"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
)

// The missing-Notify check (AMBI_VERIFY_NOTIFY=1, draft "可观察状态与局部重算"
// §4.1). Every Render and component Build runs a second time right away,
// with runtime mutations suppressed (rechecking); the second output, the
// twin, is never built, so it stays as Render returned it (building lowers
// some elements in place, like Field naming its control). A twin that
// differs means Render is not idempotent. After each committed frame that
// was built, the views the frame reused render again, and the components
// they show build again, and are compared with their twins: a difference
// means state the output reads changed without Notify, so the window shows
// stale UI. Each difference is reported once to OnError.
//
// It is a diagnostic, not a proof: it covers the states the run reaches,
// and functions compare equal when both are set, so state read only inside
// a closure (a List row, a Canvas paint function) goes unchecked. Writes
// through the application's own pointers cannot be suppressed, hence the
// idempotency rule on Render and Build. A Handle made by the rerun itself
// is inert; Update or Go on a Handle the view kept from an earlier Render
// is not suppressed. Render and Build run two or three times per output,
// so tests that count calls fail under the check.
//
// The same twins count wasted runs for AMBI_PROFILE_WASTED (ambi_metrics
// builds): a run whose twin equals the previous twin (sameOutput) changed
// nothing on screen.

// notifyTwin is the second output of a Render or Build.
type notifyTwin struct {
	el    Element
	owner *viewEntry // the view rendering it or the component's view
	gen   uint64     // generation it was made in
}

// twinView renders e's view again after Render returned e.el. It reports
// whether the output equals the previous one, for AMBI_PROFILE_WASTED.
func (w *windowRuntime) twinView(e *viewEntry) (wasted bool) {
	el, failed := w.rerun(func() Element {
		return e.view.Render(&Cx{w: w, view: e.view, direction: e.direction, th: e.themeSnapshot})
	})
	old, had := w.notifyTwins[e]
	w.setTwin(e, notifyTwin{el: el, owner: e, gen: w.gen})
	if w.verifyNotify {
		if d := cmp.Or(failed, outputDiff(e.el, el)); d != "" {
			w.reportUnstable(fmt.Sprintf("view %T %s", e.view, atScope(e.scope)), "Render", d)
		}
	}
	return w.metricWasted() && had && failed == "" && sameOutput(old.el, el)
}

// twinComponent builds component c of view e again after Build returned
// r.el. It reports whether the output equals that of the component built
// at the same place last time, for AMBI_PROFILE_WASTED: a view that renders
// again returns new components, so the place (view, scope, type and order)
// stands for the component.
func (w *windowRuntime) twinComponent(e *viewEntry, c Element, r builtComponent) (wasted bool) {
	el, failed := w.rerunBuild(e, c, r)
	return w.recordComponentTwin(e, c, r, el, failed)
}

func (w *windowRuntime) recordComponentTwin(e *viewEntry, c Element, r builtComponent, el Element, failed string) (wasted bool) {
	if w.verifyNotify {
		w.setTwin(c, notifyTwin{el: el, owner: e, gen: w.gen})
		if d := cmp.Or(failed, outputDiff(r.el, el)); d != "" {
			w.reportUnstable(fmt.Sprintf("component %T %s in view %T", c, atScope(r.scope), e.view), "Build", d)
		}
	}
	if !w.metricWasted() {
		return false
	}
	at := compOrder{owner: e, output: e.output, scope: r.scope, typ: reflect.TypeOf(c)}
	if w.compOrders == nil {
		w.compOrders, w.compTwins = map[compOrder]int{}, map[compSlot]Element{}
	}
	slot := compSlot{owner: e, scope: r.scope, typ: at.typ, n: w.compOrders[at]}
	w.compOrders[at]++
	old, had := w.compTwins[slot]
	w.compTwins[slot] = el
	return had && failed == "" && sameOutput(old, el)
}

// compSlot is the place of a component in its view's output: the n-th
// component of its type built under scope.
type compSlot struct {
	owner *viewEntry
	scope string
	typ   reflect.Type
	n     int
}

// compOrder counts the components of a type built under a scope for one
// output of a view.
type compOrder struct {
	owner  *viewEntry
	output uint64
	scope  string
	typ    reflect.Type
}

func (w *windowRuntime) setTwin(key any, t notifyTwin) {
	if w.twins {
		if tx := w.activeFrameTx(); tx != nil {
			tx.saveTwin(key, w.notifyTwins)
		}
	}
	if w.notifyTwins == nil {
		w.notifyTwins = map[any]notifyTwin{}
	}
	w.notifyTwins[key] = t
}

// pruneTwins drops the twins of views and components the window no longer
// shows, after a committed frame that was built.
func (w *windowRuntime) pruneTwins() {
	for k, t := range w.notifyTwins {
		live := w.views[t.owner.view] == t.owner
		if _, ok := k.(*viewEntry); !ok && live {
			_, live = t.owner.comps[k.(Element)]
		}
		if !live {
			delete(w.notifyTwins, k)
		}
	}
	for k := range w.compTwins {
		if w.views[k.owner.view] != k.owner {
			delete(w.compTwins, k)
		}
	}
	clear(w.compOrders) // the outputs built in the frame are complete
}

// reportUnstable reports once per view or component and scope that two
// outputs in a row differ.
func (w *windowRuntime) reportUnstable(what, method, d string) {
	if w.notifyUnstable[what] {
		return
	}
	if w.notifyUnstable == nil {
		w.notifyUnstable = map[string]bool{}
	}
	w.notifyUnstable[what] = true
	w.app.reportError(fmt.Errorf("ui: AMBI_VERIFY_NOTIFY: %s is not idempotent: %s ran twice with the same state and returned different outputs: %s", what, method, d))
}

func (w *windowRuntime) reportMissingDerived(n *derivedNode) {
	key := fmt.Sprintf("stale derived %p", n)
	if w.notifyUnstable[key] {
		return
	}
	if w.notifyUnstable == nil {
		w.notifyUnstable = make(map[string]bool)
	}
	w.notifyUnstable[key] = true
	w.app.reportError(fmt.Errorf("ui: AMBI_VERIFY_NOTIFY: %s read state that changed without a Value write", key))
}

// rerun runs a Render or Build with runtime mutations suppressed. failed
// describes a panic.
func (w *windowRuntime) rerun(fn func() Element) (el Element, failed string) {
	domain := w.app.valueDomain()
	defer domain.restore(domain.enter(valueAppCheck))
	w.rechecking = true
	w.reruns++
	w.rerunning.Store(w.reruns)
	defer func() {
		w.rechecking = false
		w.rerunning.Store(0)
		if r := recover(); r != nil {
			el, failed = nil, fmt.Sprintf("panicked when run again: %v", r)
		}
	}()
	el = valueCheckOutput(fn)
	if el != nil && isNilElement(el) {
		el = nil
	}
	return el, ""
}

// Unbound Values have no application whose phase they can check. Only while
// some diagnostic callback is running do their writes inspect this goroutine's
// stack. A simultaneous headless application on another goroutine can still
// write its unbound Values.
var valueChecks atomic.Int64

// Keep a real entry PC for inValueCheck across compiler optimizations.
//
//go:noinline
func valueCheckOutput(fn func() Element) Element {
	valueChecks.Add(1)
	defer valueChecks.Add(-1)
	return fn()
}

func inValueCheck() bool {
	return valueStackContains(reflect.ValueOf(valueCheckOutput).Pointer())
}

func inDerivedComputation() bool {
	return valueStackContains(reflect.ValueOf(withDerivedClock).Pointer())
}

func valueStackContains(entry uintptr) bool {
	var local [32]uintptr
	pcs := local[:]
	for {
		n := runtime.Callers(2, pcs)
		frames := runtime.CallersFrames(pcs[:n])
		for {
			f, more := frames.Next()
			if f.Entry == entry {
				return true
			}
			if !more {
				break
			}
		}
		if n < len(pcs) {
			return false
		}
		pcs = make([]uintptr, len(pcs)*2)
	}
}

// recheck reruns a Render or Build and describes how its output differs
// from old.
func (w *windowRuntime) recheck(old Element, fn func() Element) (Element, string) {
	el, failed := w.rerun(fn)
	if failed != "" {
		return nil, failed
	}
	return el, outputDiff(old, el)
}

func (w *windowRuntime) rerunBuild(e *viewEntry, c Element, r builtComponent) (Element, string) {
	bc, ok := c.(componentBuilder)
	if !ok {
		return nil, ""
	}
	return w.rerun(func() Element {
		return bc.Build(&Cx{w: w, view: e.view, scope: r.scope, scoped: true, direction: r.direction, th: r.theme})
	})
}

// verifyNotifyReuse re-renders the views and rebuilds the components that
// the committed frame f reused and reports outputs that differ from their
// twins.
func (w *windowRuntime) verifyNotifyReuse(f *frame) {
	w.recheckingDerivedReuse = true
	defer func() { w.recheckingDerivedReuse = false }()
	// A view rendered in f built its components afresh (renderView resets
	// comps); one f reused kept its Build results, and one reused within a
	// reused subtree was not even visited (its results keep an older seen):
	// every result not built in f is checked.
	var views []*viewEntry
	for _, e := range w.views {
		if e.el != nil && !e.dirty {
			views = append(views, e)
		}
	}
	slices.SortFunc(views, func(a, b *viewEntry) int { return strings.Compare(a.scope, b.scope) })
	var reported map[any]uint64
	report := func(key any, output uint64, err error) {
		if reported == nil {
			reported = map[any]uint64{}
		}
		reported[key] = output
		if out, ok := w.notifyReported[key]; !ok || out != output {
			w.app.reportError(err)
		}
	}
	const stale = "ui: AMBI_VERIFY_NOTIFY: %s %s output without Notify (state it reads changed without Cx.Notify or Cx.NotifyView): %s"
	for _, e := range views {
		if t, ok := w.notifyTwins[e]; ok && e.rendered != f.gen {
			if _, d := w.recheck(t.el, func() Element {
				return e.view.Render(&Cx{w: w, view: e.view, direction: e.direction, th: e.themeSnapshot})
			}); d != "" {
				report(e, e.output, fmt.Errorf(stale, fmt.Sprintf("view %T %s", e.view, atScope(e.scope)), "rendered different", d))
				if w.closed {
					return
				}
			}
		}
		var comps []Element
		for c := range e.comps {
			if t, ok := w.notifyTwins[c]; ok && t.gen != f.gen && !e.comps[c].dirty {
				comps = append(comps, c)
			}
		}
		slices.SortFunc(comps, func(a, b Element) int {
			if c := strings.Compare(e.comps[a].scope, e.comps[b].scope); c != 0 {
				return c
			}
			return strings.Compare(reflect.TypeOf(a).String(), reflect.TypeOf(b).String())
		})
		for _, c := range comps {
			r := e.comps[c]
			el, failed := w.rerunBuild(e, c, r)
			if d := cmp.Or(failed, outputDiff(w.notifyTwins[c].el, el)); d != "" {
				report(c, e.output, fmt.Errorf(stale, fmt.Sprintf("component %T %s in view %T", c, atScope(r.scope), e.view), "built different", d))
				if w.closed {
					return
				}
			}
		}
	}
	w.notifyReported = reported
}

// outputDiff describes the first difference between two Render or Build
// outputs, or returns "" when they describe the same UI. Element trees are
// compared by value, all fields included. Identity stands for what an
// output refers to rather than describes: embedded views (and every
// pointer to a View), Refs, channels. Functions, typically closures made
// afresh by each Render, compare equal when both are set or both nil. Other
// pointers are equal when they are the same pointer or point to equal
// values, so models and data shared by both outputs cost nothing.
func outputDiff(a, b Element) string {
	d := outputDiffer{}
	if d.equal(reflect.ValueOf(&a).Elem(), reflect.ValueOf(&b).Elem()) {
		return ""
	}
	return d.report
}

// sameOutput reports whether two outputs are known to describe the same
// UI: outputDiff finds no difference and neither holds a function that
// computes content, such as a List row, a key or a Canvas paint function,
// which might return something else now. Event handlers do not count.
func sameOutput(a, b Element) bool {
	d := outputDiffer{}
	return d.equal(reflect.ValueOf(&a).Elem(), reflect.ValueOf(&b).Elem()) && !d.opaque
}

// isHandler reports whether functions of type t handle events: they take
// a *Cx first and return nothing or whether they handled the event.
func isHandler(t reflect.Type) bool {
	return t.NumIn() > 0 && t.In(0) == cxType && (t.NumOut() == 0 || t.NumOut() == 1 && t.Out(0).Kind() == reflect.Bool)
}

var (
	cxType             = reflect.TypeFor[*Cx]()
	viewType           = reflect.TypeFor[View]()
	elementType        = reflect.TypeFor[Element]()
	refType            = reflect.TypeFor[*Ref]()
	baseType           = reflect.TypeFor[base]()
	imageDataPtrType   = reflect.TypeFor[*ImageData]()
	imageDataValType   = reflect.TypeFor[ImageData]()
	imageDataRGBAField = imageDataFieldIdx("rgba")
	imageDataKeyField  = imageDataFieldIdx("key")
	imageDataVerField  = imageDataFieldIdx("version")
)

func imageDataFieldIdx(name string) int {
	if f, ok := reflect.TypeFor[ImageData]().FieldByName(name); ok {
		return f.Index[0]
	}
	return -1
}

type outputDiffer struct {
	path    []diffStep
	visited map[diffVisit]bool
	report  string
	opaque  bool // met a function that computes content (sameOutput)
}

// diffStep is a step of the path from the output root to a value.
type diffStep struct {
	struc reflect.Type  // the struct of a field step
	field int           // field index, or -1
	index int           // slice or array index, or -1
	key   reflect.Value // map key, when valid
	elem  reflect.Type  // the element type of an element step, with id
	id    string
}

type diffVisit struct {
	a, b uintptr
	typ  reflect.Type
}

func (d *outputDiffer) equal(a, b reflect.Value) bool {
	t := a.Type()
	switch a.Kind() {
	case reflect.Bool:
		return a.Bool() == b.Bool() || d.differ(strconv.FormatBool(a.Bool()), strconv.FormatBool(b.Bool()))
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		return a.Int() == b.Int() || d.differ(strconv.FormatInt(a.Int(), 10), strconv.FormatInt(b.Int(), 10))
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64, reflect.Uintptr:
		return a.Uint() == b.Uint() || d.differ(strconv.FormatUint(a.Uint(), 10), strconv.FormatUint(b.Uint(), 10))
	case reflect.Float32, reflect.Float64:
		x, y := a.Float(), b.Float()
		return x == y || math.IsNaN(x) && math.IsNaN(y) || d.differ(strconv.FormatFloat(x, 'g', -1, t.Bits()), strconv.FormatFloat(y, 'g', -1, t.Bits()))
	case reflect.Complex64, reflect.Complex128:
		return a.Complex() == b.Complex() || d.differ(fmt.Sprint(a.Complex()), fmt.Sprint(b.Complex()))
	case reflect.String:
		return a.String() == b.String() || d.differ(quoteDiff(a.String()), quoteDiff(b.String()))
	case reflect.Func:
		if !a.IsNil() && !isHandler(t) {
			d.opaque = true
		}
		return a.IsNil() == b.IsNil() || d.differ(nilOr(a.IsNil(), "func"), nilOr(b.IsNil(), "func"))
	case reflect.Chan, reflect.UnsafePointer:
		return a.Pointer() == b.Pointer() || d.differ("a different "+t.String(), "")
	case reflect.Interface:
		if a.IsNil() || b.IsNil() {
			return a.IsNil() == b.IsNil() || d.differ(dynamicType(a), dynamicType(b))
		}
		x, y := a.Elem(), b.Elem()
		if x.Type() != y.Type() {
			return d.differ(x.Type().String(), y.Type().String())
		}
		return d.equal(x, y)
	case reflect.Pointer:
		if a.Pointer() == b.Pointer() {
			return true
		}
		if a.IsNil() || b.IsNil() {
			return d.differ(nilOr(a.IsNil(), t), nilOr(b.IsNil(), t))
		}
		k := pointerKindOf(t)
		if k.identity {
			return d.differ("a different "+t.String(), "")
		}
		if k.imageData {
			da := (*ImageData)(a.UnsafePointer())
			db := (*ImageData)(b.UnsafePointer())
			return d.equalImageData(da, db)
		}
		if k.element {
			s := diffStep{field: -1, index: -1, elem: t}
			if k.base >= 0 {
				s.id = a.Elem().Field(k.base).Field(0).String()
			}
			d.path = append(d.path, s)
			defer func() { d.path = d.path[:len(d.path)-1] }()
		}
		if !d.visit(a.Pointer(), b.Pointer(), t) {
			return true
		}
		return d.equal(a.Elem(), b.Elem())
	case reflect.Struct:
		if t == imageDataValType {
			return d.equalImageDataValues(a, b)
		}
		for i := range a.NumField() {
			d.path = append(d.path, diffStep{struc: t, field: i, index: -1})
			ok := d.equal(a.Field(i), b.Field(i))
			d.path = d.path[:len(d.path)-1]
			if !ok {
				return false
			}
		}
		return true
	case reflect.Slice: // nil and empty describe the same UI
		if a.Len() != b.Len() {
			return d.differ("len "+strconv.Itoa(a.Len()), "len "+strconv.Itoa(b.Len()))
		}
		if a.Len() == 0 || a.UnsafePointer() == b.UnsafePointer() {
			return true
		}
		return d.elements(a, b)
	case reflect.Array:
		return d.elements(a, b)
	case reflect.Map:
		if a.Len() != b.Len() {
			return d.differ("len "+strconv.Itoa(a.Len()), "len "+strconv.Itoa(b.Len()))
		}
		if a.Len() == 0 || a.UnsafePointer() == b.UnsafePointer() || !d.visit(a.Pointer(), b.Pointer(), t) {
			return true
		}
		for it := a.MapRange(); it.Next(); {
			d.path = append(d.path, diffStep{field: -1, index: -1, key: it.Key()})
			y := b.MapIndex(it.Key())
			ok := y.IsValid() && d.equal(it.Value(), y) || !y.IsValid() && d.differ("set", "missing")
			d.path = d.path[:len(d.path)-1]
			if !ok {
				return false
			}
		}
		return true
	}
	return d.differ("unsupported "+t.String(), "")
}

func (d *outputDiffer) elements(a, b reflect.Value) bool {
	for i := range a.Len() {
		d.path = append(d.path, diffStep{field: -1, index: i})
		ok := d.equal(a.Index(i), b.Index(i))
		d.path = d.path[:len(d.path)-1]
		if !ok {
			return false
		}
	}
	return true
}

// visit reports whether the pair is new, breaking cycles.
func (d *outputDiffer) visit(a, b uintptr, t reflect.Type) bool {
	if d.visited == nil {
		d.visited = map[diffVisit]bool{}
	}
	k := diffVisit{a, b, t}
	if d.visited[k] {
		return false
	}
	d.visited[k] = true
	return true
}

// differ records the difference at the current path and returns false.
// An empty new value means the old one describes the difference alone.
func (d *outputDiffer) differ(old, new string) bool {
	var s strings.Builder
	id, at := "", 0
	for i, p := range d.path {
		if p.elem != nil && p.id != "" {
			id = joinID(id, p.id)
			at = i
		}
	}
	if id != "" {
		fmt.Fprintf(&s, "at %q: ", id)
	}
	for i, p := range d.path[at:] {
		switch {
		case p.elem != nil:
			if i > 0 {
				s.WriteByte(' ')
			}
			s.WriteString(p.elem.String())
		case p.field >= 0:
			if f := p.struc.Field(p.field); !f.Anonymous {
				s.WriteString("." + f.Name)
			}
		case p.key.IsValid():
			s.WriteString("[" + mapKey(p.key) + "]")
		default:
			s.WriteString("[" + strconv.Itoa(p.index) + "]")
		}
	}
	if s.Len() > 0 {
		s.WriteString(": ")
	}
	s.WriteString(old)
	if new != "" {
		s.WriteString(" -> " + new)
	}
	d.report = s.String()
	return false
}

// pointerKind is what outputDiff needs to know about a pointer type.
type pointerKind struct {
	identity  bool // compared by identity
	imageData bool // *ImageData: snapshotted under lock without inspecting subs
	element   bool // an Element: a step of the reported path
	base      int  // field index of the embedded base of an element, or -1
}

var pointerKinds sync.Map // reflect.Type -> pointerKind

func pointerKindOf(t reflect.Type) pointerKind {
	if k, ok := pointerKinds.Load(t); ok {
		return k.(pointerKind)
	}
	k := pointerKind{
		identity:  t == refType || t.Implements(viewType),
		imageData: t == imageDataPtrType,
		element:   t.Implements(elementType),
		base:      -1,
	}
	if e := t.Elem(); e.Kind() == reflect.Struct {
		for i := range e.NumField() {
			if f := e.Field(i); f.Anonymous && f.Type == baseType {
				k.base = i
				break
			}
		}
	}
	pointerKinds.Store(t, k)
	return k
}

func (d *outputDiffer) equalImageData(da, db *ImageData) bool {
	if da == db {
		return true
	}
	if da == nil || db == nil {
		return d.differ(nilOr(da == nil, "*ui.ImageData"), nilOr(db == nil, "*ui.ImageData"))
	}
	// Take independent immutable snapshots under lock so two pointers never lock
	// simultaneously and subscription maps (subs) are never touched.
	rgbaA, keyA, verA := da.snapshot()
	rgbaB, keyB, verB := db.snapshot()
	return d.compareImageSnapshots(keyA, verA, rgbaA, keyB, verB, rgbaB)
}

func (d *outputDiffer) equalImageDataValues(a, b reflect.Value) bool {
	if a.CanAddr() && b.CanAddr() {
		return d.equalImageData((*ImageData)(a.Addr().UnsafePointer()), (*ImageData)(b.Addr().UnsafePointer()))
	}
	var keyA, keyB, verA, verB uint64
	if imageDataKeyField >= 0 {
		keyA, keyB = a.Field(imageDataKeyField).Uint(), b.Field(imageDataKeyField).Uint()
	}
	if imageDataVerField >= 0 {
		verA, verB = a.Field(imageDataVerField).Uint(), b.Field(imageDataVerField).Uint()
	}
	var rgbaPtrA, rgbaPtrB uintptr
	if imageDataRGBAField >= 0 {
		rgbaPtrA, rgbaPtrB = a.Field(imageDataRGBAField).Pointer(), b.Field(imageDataRGBAField).Pointer()
	}
	return d.compareImageSnapshots(keyA, verA, rgbaPtrA, keyB, verB, rgbaPtrB)
}

func (d *outputDiffer) compareImageSnapshots(keyA, verA uint64, rgbaA any, keyB, verB uint64, rgbaB any) bool {
	diffField := func(field int, oldStr, newStr string) bool {
		d.path = append(d.path, diffStep{struc: imageDataValType, field: field, index: -1})
		ok := d.differ(oldStr, newStr)
		d.path = d.path[:len(d.path)-1]
		return ok
	}
	if keyA != keyB {
		return diffField(imageDataKeyField, strconv.FormatUint(keyA, 10), strconv.FormatUint(keyB, 10))
	}
	if verA != verB {
		return diffField(imageDataVerField, strconv.FormatUint(verA, 10), strconv.FormatUint(verB, 10))
	}
	if rgbaA != rgbaB {
		return diffField(imageDataRGBAField, "a different *image.RGBA", "")
	}
	return true
}

func dynamicType(v reflect.Value) string {
	if v.IsNil() {
		return "nil"
	}
	return v.Elem().Type().String()
}

func nilOr(isNil bool, v any) string {
	if isNil {
		return "nil"
	}
	return fmt.Sprint(v)
}

func quoteDiff(s string) string {
	if len(s) > 80 {
		s = s[:77] + "..."
	}
	return strconv.Quote(s)
}

func mapKey(k reflect.Value) string {
	switch k.Kind() {
	case reflect.String:
		return quoteDiff(k.String())
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		return strconv.FormatInt(k.Int(), 10)
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64, reflect.Uintptr:
		return strconv.FormatUint(k.Uint(), 10)
	}
	return k.Type().String()
}
