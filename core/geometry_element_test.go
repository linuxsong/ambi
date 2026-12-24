package core

import (
	"math"
	"strings"
	"testing"
)

type stubElem struct {
	tag string
}

func (*stubElem) isElement() {}

type stubNilElem struct{}

func (*stubNilElem) isElement() {}

type stubValueElem struct{}

func (stubValueElem) isElement() {}

func assertPanics(t *testing.T, label string, fn func()) any {
	t.Helper()
	var recovered any
	func() {
		defer func() { recovered = recover() }()
		fn()
	}()
	if recovered == nil {
		t.Fatalf("%s: expected panic, got none", label)
	}
	return recovered
}

func assertLifecyclePanic(t *testing.T, label string, fn func()) {
	t.Helper()
	r := assertPanics(t, label, fn)
	lpe, ok := r.(lifecyclePhaseError)
	if !ok || !lpe.isLifecyclePhaseError() || lpe.Error() == "" {
		t.Fatalf("%s: expected lifecyclePhaseError, got %T (%v)", label, r, r)
	}
}

func TestRectGeometryAndNaNSafety(t *testing.T) {
	t.Parallel()
	nan := float32(math.NaN())
	r := Rect{X: 10, Y: 20, Width: 100, Height: 60}

	if r.Empty() {
		t.Fatalf("expected non-empty rect")
	}
	if !(Rect{}).Empty() || !(Rect{Width: -1, Height: 10}).Empty() || !(Rect{X: nan, Width: 10, Height: 10}).Empty() {
		t.Fatalf("expected zero, negative, and NaN rects to be empty")
	}
	if got := r.Center(); got != (Point{X: 60, Y: 50}) {
		t.Fatalf("Center() = %+v, want {60 50}", got)
	}
	if !r.Contains(Point{X: 10, Y: 20}) || r.Contains(Point{X: 110, Y: 20}) || r.Contains(Point{X: nan, Y: 30}) {
		t.Fatalf("Contains boundary or NaN check failed")
	}

	tests := []struct {
		name string
		a, b Rect
		want Rect
	}{
		{"overlap", Rect{0, 0, 20, 20}, Rect{10, 5, 30, 10}, Rect{10, 5, 10, 10}},
		{"disjoint", Rect{0, 0, 10, 10}, Rect{20, 20, 10, 10}, Rect{20, 20, 0, 0}},
		{"nan", Rect{nan, 0, 10, 10}, Rect{0, 0, 10, 10}, Rect{}},
		{"empty", Rect{}, Rect{0, 0, 10, 10}, Rect{}},
	}
	for _, tc := range tests {
		if got := tc.a.Intersect(tc.b); got != tc.want {
			t.Fatalf("%s: Intersect = %+v, want %+v", tc.name, got, tc.want)
		}
	}

	unionTests := []struct {
		name string
		a, b Rect
		want Rect
	}{
		{"both", Rect{10, 20, 30, 40}, Rect{0, 25, 50, 10}, Rect{0, 20, 50, 40}},
		{"firstEmpty", Rect{}, Rect{5, 6, 7, 8}, Rect{5, 6, 7, 8}},
		{"secondEmpty", Rect{5, 6, 7, 8}, Rect{X: nan, Width: 2, Height: 2}, Rect{5, 6, 7, 8}},
		{"bothEmpty", Rect{}, Rect{Width: 0, Height: 5}, Rect{}},
	}
	for _, tc := range unionTests {
		if got := tc.a.Union(tc.b); got != tc.want {
			t.Fatalf("%s: Union = %+v, want %+v", tc.name, got, tc.want)
		}
	}

	if got := r.Inset(10); got != (Rect{20, 30, 80, 40}) {
		t.Fatalf("Inset(10) = %+v, want {20 30 80 40}", got)
	}
	if got := r.Inset(100); got != (Rect{60, 50, 0, 0}) {
		t.Fatalf("Inset(100) collapse = %+v, want {60 50 0 0}", got)
	}
	if got := r.Inset(-5); got != (Rect{5, 15, 110, 70}) {
		t.Fatalf("Inset(-5) expand = %+v, want {5 15 110 70}", got)
	}
	if got := r.Inset(nan); got != (Rect{}) {
		t.Fatalf("Inset(NaN) = %+v, want zero Rect", got)
	}
	if got := (Rect{X: nan, Width: 10, Height: 10}).Inset(1); got != (Rect{}) {
		t.Fatalf("NaN Rect.Inset = %+v, want zero Rect", got)
	}
	sz := Size{Width: 12, Height: 34}
	if sz.Width != 12 || sz.Height != 34 {
		t.Fatalf("unexpected Size %+v", sz)
	}
}

func TestNodeIDBitPackingAndRef(t *testing.T) {
	t.Parallel()
	if (NodeID(0)).Valid() {
		t.Fatalf("zero NodeID must be invalid")
	}
	cases := []struct {
		gen  uint64
		slot uint32
	}{
		{1, 7},
		{42, 999},
		{nodeGenMask, nodeSlotMask},
		{0, 1},
	}
	for _, tc := range cases {
		id := packNodeID(tc.gen, tc.slot)
		if !id.Valid() {
			t.Fatalf("packNodeID(%d, %d) should be valid", tc.gen, tc.slot)
		}
		if got := nodeGeneration(id); got != tc.gen {
			t.Fatalf("nodeGeneration = %d, want %d", got, tc.gen)
		}
		if got := nodeSlotIndex(id); got != tc.slot {
			t.Fatalf("nodeSlotIndex = %d, want %d", got, tc.slot)
		}
	}

	var nilRef *Ref
	if nilRef.NodeID() != 0 {
		t.Fatalf("nil Ref.NodeID must return 0")
	}
	nilRef.bind(packNodeID(2, 5))
	nilRef.unbind()

	ref := NewRef()
	if ref.NodeID() != 0 {
		t.Fatalf("fresh Ref.NodeID must return 0")
	}
	id := packNodeID(9, 123)
	ref.bind(id)
	if ref.NodeID() != id {
		t.Fatalf("Ref.NodeID = %d, want %d", ref.NodeID(), id)
	}
	ref.unbind()
	if ref.NodeID() != 0 || ref.ownerTree != nil {
		t.Fatalf("unbound Ref = (%d, %p), want (0, nil)", ref.NodeID(), ref.ownerTree)
	}

	tree := newTreeStore(NewApp())
	ref.bindToTree(tree, id)
	if ref.NodeID() != id || ref.ownerTree != tree {
		t.Fatalf("bindToTree Ref = (%d, %p), want (%d, %p)", ref.NodeID(), ref.ownerTree, id, tree)
	}
	ref.unbind()
	if ref.NodeID() != 0 || ref.ownerTree != nil {
		t.Fatalf("unbind after bindToTree Ref = (%d, %p), want (0, nil)", ref.NodeID(), ref.ownerTree)
	}
}

func TestElementWrappersAndNilCheck(t *testing.T) {
	t.Parallel()
	if !isNilElement(nil) {
		t.Fatalf("nil must be nil element")
	}
	if isNilElement(emptySlotSingleton) {
		t.Fatalf("emptySlotSingleton must never be treated as nil")
	}
	var typedNil *stubNilElem
	if !isNilElement(typedNil) {
		t.Fatalf("typed-nil pointer must be nil element")
	}
	var typedNilIdentity *identityElement
	if !isNilElement(typedNilIdentity) || typedNilIdentity.wrappedChild() != nil {
		t.Fatalf("typed-nil identityElement must report nil without reflection")
	}
	var typedNilEnv *envElement
	if !isNilElement(typedNilEnv) || typedNilEnv.wrappedChild() != nil {
		t.Fatalf("typed-nil envElement must report nil without reflection")
	}
	if isNilElement(stubValueElem{}) {
		t.Fatalf("value element must not be nil")
	}

	var nilCheck nilCheckable = typedNilIdentity
	if !nilCheck.isNilElem() {
		t.Fatalf("expected nilCheckable to report true")
	}

	empties := []Element{nil, emptySlotSingleton, typedNil}
	gk := NewGlobalKey()
	if !gk.Valid() || NewGlobalKey() == gk || (GlobalKey{}).Valid() {
		t.Fatalf("GlobalKey uniqueness or validity failed")
	}
	envKey := NewEnvironmentKey("default")
	for _, em := range empties {
		if Keyed("a/b", em) != emptySlotSingleton {
			t.Fatalf("Keyed on empty child must return emptySlotSingleton")
		}
		if GlobalKeyed(gk, em) != emptySlotSingleton {
			t.Fatalf("GlobalKeyed on empty child must return emptySlotSingleton")
		}
		if WithID("id", em) != emptySlotSingleton {
			t.Fatalf("WithID on empty child must return emptySlotSingleton")
		}
		if WithScopeID("scope", em) != emptySlotSingleton {
			t.Fatalf("WithScopeID on empty child must return emptySlotSingleton")
		}
		if WithEnvironment(envKey, "x", em) != emptySlotSingleton {
			t.Fatalf("WithEnvironment on empty child must return emptySlotSingleton")
		}
	}

	leaf := &stubElem{tag: "leaf"}
	wrapped := []Element{
		Keyed("a/b/c", leaf),
		GlobalKeyed(gk, leaf),
		WithID("btn", leaf),
		WithScopeID("form", leaf),
		WithEnvironment(envKey, "override", leaf),
	}
	for i, el := range wrapped {
		tw, ok := el.(transparentWrapper)
		if !ok {
			t.Fatalf("wrapper %d does not implement transparentWrapper", i)
		}
		if tw.wrappedChild() != leaf {
			t.Fatalf("wrapper %d wrappedChild mismatch", i)
		}
		if isNilElement(el) {
			t.Fatalf("non-nil wrapper %d reported nil", i)
		}
	}
}

func TestEscapeAndJoinPathRoundTrip(t *testing.T) {
	t.Parallel()
	segments := []string{
		"",
		"plain",
		"a/b/c",
		"100%",
		"%2F",
		"%25",
		"dir/%2F/file%name/",
		"中文/路径%",
	}
	for _, seg := range segments {
		esc := EscapePathSegment(seg)
		if strings.ContainsRune(esc, '/') {
			t.Fatalf("EscapePathSegment(%q) = %q still contains '/'", seg, esc)
		}
		got, err := unescapePathSegment(esc)
		if err != nil || got != seg {
			t.Fatalf("round-trip failed for %q -> %q -> (%q, %v)", seg, esc, got, err)
		}
	}

	if got := JoinPath("", "", ""); got != "" {
		t.Fatalf("JoinPath all empty = %q, want empty", got)
	}
	if got := JoinPath("", "only", ""); got != "only" {
		t.Fatalf("JoinPath single = %q, want only", got)
	}
	if got := JoinPath("scope", "", "a/b", "100%"); got != "scope/a%2Fb/100%25" {
		t.Fatalf("JoinPath = %q, want scope/a%%2Fb/100%%25", got)
	}
	for _, bad := range []string{"%", "%2", "%2f", "%20"} {
		if _, err := unescapePathSegment(bad); err == nil {
			t.Fatalf("expected error for invalid escape %q", bad)
		}
	}
}
