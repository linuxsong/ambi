package core

import (
	"errors"
	"math"
	"reflect"
	"runtime"
	"testing"
)

type uncompErr struct {
	tags []string
}

func (e uncompErr) Error() string { return "uncomp" }

type compErr struct {
	code int
}

func (e compErr) Error() string { return "comp" }

type errFloatPair struct {
	Err error
	Val float64
}

type idFloatPair struct {
	ID  int
	Val float64
}

type unexportedStruct struct {
	id  int
	val float64
	err error
}

type testSub struct {
	hits int
	fn   func(dirty bool)
}

func (s *testSub) onInvalidate(_ *notifyPass, dirty bool) {
	s.hits++
	if s.fn != nil {
		s.fn(dirty)
	}
}

func TestCmpKindFiveTierAndValuesEqual(t *testing.T) {
	t.Parallel()
	nan := math.NaN()
	nan32 := float32(math.NaN())

	if got := classifyCmpKind[int](); got != cmpDirect {
		t.Fatalf("int classified as %d, want cmpDirect", got)
	}
	if got := classifyCmpKind[float32](); got != cmpFloat32 {
		t.Fatalf("float32 classified as %d, want cmpFloat32", got)
	}
	if got := classifyCmpKind[float64](); got != cmpFloat64 {
		t.Fatalf("float64 classified as %d, want cmpFloat64", got)
	}
	if got := classifyCmpKind[complex64](); got != cmpComplex64 {
		t.Fatalf("complex64 classified as %d, want cmpComplex64", got)
	}
	if got := classifyCmpKind[complex128](); got != cmpComplex128 {
		t.Fatalf("complex128 classified as %d, want cmpComplex128", got)
	}
	if got := classifyCmpKind[idFloatPair](); got != cmpCompositeFloat {
		t.Fatalf("idFloatPair classified as %d, want cmpCompositeFloat", got)
	}
	if got := classifyCmpKind[errFloatPair](); got != cmpInterface {
		t.Fatalf("errFloatPair classified as %d, want cmpInterface", got)
	}
	if got := classifyCmpKind[error](); got != cmpInterface {
		t.Fatalf("error classified as %d, want cmpInterface", got)
	}
	if got := classifyCmpKind[func()](); got != cmpInterface {
		t.Fatalf("func() classified as %d, want cmpInterface", got)
	}

	e1 := errors.New("e1")
	e2 := errors.New("e2")
	cases := []struct {
		name string
		a, b any
		want bool
	}{
		{"nil-nil", nil, nil, true},
		{"nil-val", nil, 1, false},
		{"diff-types", int(1), int64(1), false},
		{"direct-eq", "abc", "abc", true},
		{"direct-ne", "abc", "def", false},
		{"nan-nan", nan, nan, true},
		{"negzero-poszero", math.Copysign(0, -1), 0.0, true},
		{"f32-nan", nan32, nan32, true},
		{"complex-nan", complex(nan, 1), complex(nan, 1), true},
		{"complex-diff", complex(nan, 1), complex(nan, 2), false},
		{"composite-nan-same-id", idFloatPair{1, nan}, idFloatPair{1, nan}, true},
		{"composite-nan-diff-id", idFloatPair{1, nan}, idFloatPair{2, nan}, false},
		{"iface-uncomp-never-panics", errFloatPair{uncompErr{[]string{"a"}}, nan}, errFloatPair{uncompErr{[]string{"a"}}, nan}, false},
		{"iface-comp-same", errFloatPair{e1, nan}, errFloatPair{e1, nan}, true},
		{"iface-comp-diff", errFloatPair{e1, nan}, errFloatPair{e2, nan}, false},
		{"unexported-same", unexportedStruct{1, nan, e1}, unexportedStruct{1, nan, e1}, true},
		{"unexported-diff-id", unexportedStruct{1, nan, e1}, unexportedStruct{2, nan, e1}, false},
		{"unexported-uncomp-err", unexportedStruct{1, nan, uncompErr{[]string{"x"}}}, unexportedStruct{1, nan, uncompErr{[]string{"x"}}}, false},
		{"slice-uncomp", []int{1, 2}, []int{1, 2}, false},
		{"array-nan-eq", [2]float64{1, nan}, [2]float64{1, nan}, true},
		{"array-nan-ne", [2]float64{1, nan}, [2]float64{2, nan}, false},
		{"comp-err-eq", compErr{3}, compErr{3}, true},
	}
	for _, tc := range cases {
		if got := valuesEqual(tc.a, tc.b); got != tc.want {
			t.Fatalf("%s: valuesEqual = %v, want %v", tc.name, got, tc.want)
		}
	}
}

func TestStateEqualityAndNotifications(t *testing.T) {
	t.Parallel()
	nan := math.NaN()

	sFloat := NewState(nan)
	sub := &testSub{}
	sFloat.src.depSubscribe(sub)
	sFloat.Set(nan)
	if sub.hits != 0 {
		t.Fatalf("NaN -> NaN should skip notification, got %d", sub.hits)
	}
	sFloat.Set(math.Copysign(0, -1))
	if sub.hits != 1 {
		t.Fatalf("NaN -> -0.0 should notify once, got %d", sub.hits)
	}
	sFloat.Set(0.0)
	if sub.hits != 1 {
		t.Fatalf("-0.0 -> +0.0 should skip notification, got %d", sub.hits)
	}

	sComp := NewState(idFloatPair{ID: 1, Val: nan})
	subComp := &testSub{}
	sComp.src.depSubscribe(subComp)
	sComp.Set(idFloatPair{ID: 1, Val: nan})
	if subComp.hits != 0 {
		t.Fatalf("idFloatPair{1, NaN} -> {1, NaN} should skip, got %d", subComp.hits)
	}
	sComp.Set(idFloatPair{ID: 2, Val: nan})
	if subComp.hits != 1 {
		t.Fatalf("idFloatPair{1, NaN} -> {2, NaN} should notify, got %d", subComp.hits)
	}
	sComp.Set(idFloatPair{ID: 2, Val: 1.0})
	if subComp.hits != 2 {
		t.Fatalf("idFloatPair{2, NaN} -> {2, 1.0} should notify, got %d", subComp.hits)
	}

	sErr := NewState(errFloatPair{Err: uncompErr{[]string{"x"}}, Val: nan})
	subErr := &testSub{}
	sErr.src.depSubscribe(subErr)
	sErr.Set(errFloatPair{Err: uncompErr{[]string{"x"}}, Val: nan})
	if subErr.hits != 1 {
		t.Fatalf("uncomparable error dynamic value should notify without panicking, got %d", subErr.hits)
	}

	sErrOnly := NewState[error](uncompErr{[]string{"a"}})
	sErrOnly.Set(uncompErr{[]string{"b"}})

	sC64 := NewState(complex64(complex(float32(nan), 1)))
	sC64.Set(complex64(complex(float32(nan), 1)))
	sC128 := NewState(complex(nan, 2))
	sC128.Set(complex(nan, 2))
	sF32 := NewState(float32(nan))
	sF32.Set(float32(nan))

	sInt := NewState(10)
	sInt.Update(func(v int) int { return v + 5 })
	if sInt.Peek() != 15 {
		t.Fatalf("State.Update = %d, want 15", sInt.Peek())
	}
	assertPanics(t, "State.Update(nil)", func() { sInt.Update(nil) })

	assertPanics(t, "NewCustomState nil equal", func() { NewCustomState(1, nil) })
	cs := NewCustomState([]int{1, 2}, func(a, b []int) bool {
		if len(a) != len(b) {
			return false
		}
		for i := range a {
			if a[i] != b[i] {
				return false
			}
		}
		return true
	})
	subCS := &testSub{}
	cs.src.depSubscribe(subCS)
	cs.Set([]int{1, 2})
	if subCS.hits != 0 {
		t.Fatalf("CustomState equal slice should skip notify")
	}
	cs.Set([]int{1, 3})
	if subCS.hits != 1 {
		t.Fatalf("CustomState unequal slice should notify")
	}
	cs.Update(func(v []int) []int { return append(v, 4) })
	if len(cs.Peek()) != 3 || subCS.hits != 2 {
		t.Fatalf("CustomState.Update failed: len=%d hits=%d", len(cs.Peek()), subCS.hits)
	}
	assertPanics(t, "CustomState.Update(nil)", func() { cs.Update(nil) })
}

func TestSubListInlineCapSpillAndRemove(t *testing.T) {
	t.Parallel()
	var list subList
	subs := make([]*testSub, 8)
	for i := range subs {
		subs[i] = &testSub{}
	}
	list.add(nil)
	for i := range inlineSubCap {
		list.add(subs[i])
		list.add(subs[i]) // idempotent duplicate
	}
	if list.len() != inlineSubCap || list.idx != nil {
		t.Fatalf("at cap=%d: len=%d idx=%v, want inline only", inlineSubCap, list.len(), list.idx)
	}
	// Spill past inlineSubCap (cap + 1).
	list.add(subs[inlineSubCap])
	list.add(subs[inlineSubCap]) // duplicate in spilled mode
	if list.len() != inlineSubCap+1 || list.idx == nil {
		t.Fatalf("at cap+1: len=%d idxNil=%v", list.len(), list.idx == nil)
	}
	for i := inlineSubCap + 1; i < len(subs); i++ {
		list.add(subs[i])
	}
	var pass notifyPass
	list.notify(&pass, true)
	for i, s := range subs {
		if s.hits != 1 {
			t.Fatalf("sub[%d] hits=%d, want 1", i, s.hits)
		}
	}
	// Remove from inline slot while spilled.
	list.remove(subs[1])
	list.remove(subs[1]) // idempotent missing remove
	// Remove from spilled slot and refill back into inline hole.
	list.remove(subs[6])
	list.add(subs[1])
	list.remove(nil)
	if list.len() != len(subs)-1 {
		t.Fatalf("len after remove/refill = %d, want %d", list.len(), len(subs)-1)
	}
	for _, s := range subs {
		list.remove(s)
	}
	if list.len() != 0 || list.idx != nil || list.more != nil {
		t.Fatalf("expected fully reclaimed subList after draining, len=%d", list.len())
	}
}

func TestPhaseGatesUnboundStateCrossAppAndEnvironment(t *testing.T) {
	t.Parallel()
	// Unbound state can be freely written and peeked before binding to an App.
	unbound := NewState(1)
	unbound.Set(2)
	if unbound.Peek() != 2 || unbound.Get(nil) != 2 {
		t.Fatalf("unbound state should allow Set/Peek/Get(nil)")
	}

	app1 := newApp()
	app2 := newApp()
	cx1 := newCx(app1)
	cx2 := newCx(app2)

	if unbound.Get(cx1) != 2 {
		t.Fatalf("first tracked read should return 2")
	}
	// Verify cross-App read and write panic.
	assertLifecyclePanic(t, "cross-app State.Get", func() { unbound.Get(cx2) })

	custom := NewCustomState(10, func(a, b int) bool { return a == b })
	_ = custom.Get(cx1)
	list := NewList(1, 2, 3)
	_ = list.Len(cx1)
	comp := NewComputed(func(rc ReadContext) int { return unbound.Get(rc) * 2 })
	_ = comp.Get(cx1)
	effHandle := Effect(cx1.withScope(&componentSlot{}), func(cx *Cx) func() { return nil })

	forbiddenWritePhases := []framePhase{
		phaseBuild, phaseComputed, phaseStyle, phasePaint, phaseMeasure, phaseVerifyReadOnly,
	}
	for _, ph := range forbiddenWritePhases {
		app1.withPhase(ph, func() {
			assertLifecyclePanic(t, "State.Set/"+ph.String(), func() { unbound.Set(9) })
			assertLifecyclePanic(t, "CustomState.Set/"+ph.String(), func() { custom.Set(9) })
			assertLifecyclePanic(t, "List.Set/"+ph.String(), func() { list.Set(0, 9) })
			assertLifecyclePanic(t, "List.Replace/"+ph.String(), func() { list.Replace([]int{9}) })
			assertLifecyclePanic(t, "List.Splice/"+ph.String(), func() { list.Splice(0, 1) })
			assertLifecyclePanic(t, "Effect/"+ph.String(), func() { Effect(cx1.withScope(&componentSlot{}), func(*Cx) func() { return nil }) })
			assertLifecyclePanic(t, "EffectHandle.Dispose/"+ph.String(), func() { effHandle.Dispose() })
		})
	}
	for _, ph := range []framePhase{phaseBuild, phaseComputed} {
		app1.withPhase(ph, func() {
			assertLifecyclePanic(t, "State.Peek/"+ph.String(), func() { _ = unbound.Peek() })
			assertLifecyclePanic(t, "State.Get(nil)/"+ph.String(), func() { _ = unbound.Get(nil) })
			assertLifecyclePanic(t, "CustomState.Peek/"+ph.String(), func() { _ = custom.Peek() })
			assertLifecyclePanic(t, "Computed.Peek/"+ph.String(), func() { _ = comp.Peek() })
			assertLifecyclePanic(t, "Computed.Get(nil)/"+ph.String(), func() { _ = comp.Get(nil) })
			assertLifecyclePanic(t, "List.PeekLen/"+ph.String(), func() { _ = list.PeekLen() })
			assertLifecyclePanic(t, "List.PeekAt/"+ph.String(), func() { _ = list.PeekAt(0) })
			assertLifecyclePanic(t, "List.PeekSlice/"+ph.String(), func() { _ = list.PeekSlice() })
			assertLifecyclePanic(t, "List.PeekRange/"+ph.String(), func() { list.PeekRange(func(int, int) bool { return true }) })
		})
	}

	// EnvironmentKey zero-key guards and chain resolution with subscription.
	var zeroEnv EnvironmentKey[string]
	assertPanics(t, "WithEnvironment zero key", func() { WithEnvironment(zeroEnv, "x", &stubElem{}) })
	assertPanics(t, "ReadEnvironment zero key", func() { ReadEnvironment(cx1, zeroEnv) })
	assertPanics(t, "NewCustomEnvironmentKey nil equal", func() { NewCustomEnvironmentKey(0, nil) })

	k := NewEnvironmentKey("fallback")
	if got := ReadEnvironment(nil, k); got != "fallback" {
		t.Fatalf("nil context ReadEnvironment = %q, want fallback", got)
	}
	if got := ReadEnvironment(cx1, k); got != "fallback" {
		t.Fatalf("unset ReadEnvironment = %q, want fallback", got)
	}
	var envDep sourceCore
	var rec readRecorder
	envCx := cx1.withEnv(k.id, "dark", &envDep)
	envCx.readTarget = &rec
	if got := ReadEnvironment(envCx, k); got != "dark" {
		t.Fatalf("set ReadEnvironment = %q, want dark", got)
	}
	if len(rec.reads) != 1 || rec.reads[0].dep != &envDep {
		t.Fatalf("ReadEnvironment did not record dependency subscription")
	}
	ck := NewCustomEnvironmentKey([]int{1}, func(a, b []int) bool { return len(a) == len(b) })
	el := WithEnvironment(ck, []int{2, 3}, &stubElem{})
	envEl, ok := el.(*envElement)
	if !ok || !envEl.equal([]int{9, 8}, []int{2, 3}) || envEl.equal("bad", []int{2, 3}) {
		t.Fatalf("custom envElement equality failed")
	}

	// Source.isNilSource() zero-reflection typed-nil coverage.
	var nilState *State[int]
	var nilCustom *CustomState[int]
	var nilComp *Computed[int]
	var nilProps *propsSlot[int]
	sources := []Source[int]{nilState, nilCustom, nilComp, nilProps}
	for i, src := range sources {
		if !src.isNilSource() {
			t.Fatalf("typed-nil source %d reported isNilSource() == false", i)
		}
		if src.readSource(cx1) != 0 {
			t.Fatalf("typed-nil source %d readSource != 0", i)
		}
	}
	if unbound.isNilSource() || custom.isNilSource() || comp.isNilSource() || newPropsSlot(1).isNilSource() {
		t.Fatalf("non-nil source reported isNilSource() == true")
	}
	if unbound.readSource(cx1) != 2 {
		t.Fatalf("State.readSource mismatch")
	}
}

type unexportedIfaceHolder struct {
	v any
}

func doesAnyEqNotPanic(v any) (ok bool) {
	defer func() {
		if recover() != nil {
			ok = false
		}
	}()
	other := v
	_ = v == other
	return true
}

func assertIsComparableMatchesSpec[T any](t *testing.T, name string, v T, want bool) {
	t.Helper()
	got := IsComparable(v)
	if got != want {
		t.Fatalf("%s: IsComparable(%T) = %v, want %v", name, v, got, want)
	}
	if spec := doesAnyEqNotPanic(any(v)); got != spec {
		t.Fatalf("%s: IsComparable(%T) = %v != doesAnyEqNotPanic = %v", name, v, got, spec)
	}
}

func TestIsComparablePublicPrimitive(t *testing.T) {
	t.Parallel()

	// Uncomparable static and dynamic values (must return false).
	assertIsComparableMatchesSpec(t, "nil_slice", []int(nil), false)
	assertIsComparableMatchesSpec(t, "nil_map", map[string]int(nil), false)
	assertIsComparableMatchesSpec(t, "nil_func", (func())(nil), false)
	assertIsComparableMatchesSpec(t, "struct_blank_slice", struct {
		_  []int
		ID int
	}{nil, 1}, false)
	assertIsComparableMatchesSpec(t, "struct_blank_zero_func_array", struct {
		_  [0]func()
		ID int
	}{[0]func(){}, 1}, false)
	assertIsComparableMatchesSpec(t, "zero_func_array", [0]func(){}, false)
	assertIsComparableMatchesSpec(t, "zero_slice_array", [0][]int{}, false)
	assertIsComparableMatchesSpec(t, "any_slice", any([]int{1}), false)
	assertIsComparableMatchesSpec(t, "any_struct_blank_slice", any(struct {
		_  []int
		ID int
	}{nil, 1}), false)
	assertIsComparableMatchesSpec(t, "any_zero_func_array", any([0]func(){}), false)
	assertIsComparableMatchesSpec(t, "struct_float_and_any_slice", struct {
		A float64
		B any
	}{1.0, []int{1}}, false)
	// NaN in field A short-circuits Go's v == v before inspecting B, but the value
	// still carries an uncomparable dynamic field so IsComparable must return false.
	if IsComparable(struct {
		A float64
		B any
	}{math.NaN(), []int{1}}) {
		t.Fatal("struct{A: NaN, B: []int{1}} must not be reported comparable")
	}
	assertIsComparableMatchesSpec(t, "array_any_map", [2]any{1, map[int]int{}}, false)
	assertIsComparableMatchesSpec(t, "unexported_iface_slice", unexportedIfaceHolder{v: []int{1}}, false)

	// Comparable static and dynamic values (must return true).
	assertIsComparableMatchesSpec(t, "int", 42, true)
	assertIsComparableMatchesSpec(t, "nan_float64", math.NaN(), true)
	assertIsComparableMatchesSpec(t, "ptr_to_slice", (*[]int)(nil), true)
	assertIsComparableMatchesSpec(t, "any_nil", any(nil), true)
	assertIsComparableMatchesSpec(t, "error_nil", error(nil), true)
	assertIsComparableMatchesSpec(t, "any_int", any(42), true)
	assertIsComparableMatchesSpec(t, "any_ptr_to_slice", any((*[]int)(nil)), true)
	assertIsComparableMatchesSpec(t, "zero_any_array", [0]any{}, true)
	assertIsComparableMatchesSpec(t, "struct_blank_any_slice_id", struct {
		_  any
		ID int
	}{[]int{1}, 1}, true)
	assertIsComparableMatchesSpec(t, "struct_blank_any_slice_x", struct {
		_ any
		X any
	}{[]int{1}, 42}, true)
	assertIsComparableMatchesSpec(t, "any_struct_blank_any_slice", any(struct {
		_  any
		ID int
	}{[]int{1}, 1}), true)
	assertIsComparableMatchesSpec(t, "unexported_iface_int", unexportedIfaceHolder{v: 7}, true)
}

func TestIsComparablePlainStructZeroAllocs(t *testing.T) {
	type plainPoint struct {
		_ int
		X int
		Y string
		Z bool
	}
	v := plainPoint{X: 3, Y: "ok", Z: true}
	pt := reflect.TypeFor[plainPoint]()
	if !IsComparable(v) || typeContainsInterface(pt) || typeContainsFloat(pt) {
		t.Fatal("unexpected comparability classification for plainPoint")
	}
	// Go's reflect.(*structType).Field(i) uses zero-alloc staticuint64s on native OSes,
	// but allocates []int{i} per field on js/wasip1 (no read-only data segment).
	wantMax := float64(0)
	if runtime.GOOS == "js" || runtime.GOOS == "wasip1" {
		wantMax = float64(pt.NumField())
	}
	if allocs := testing.AllocsPerRun(100, func() {
		if !IsComparable(v) {
			t.Fatal("plainPoint must be comparable")
		}
	}); allocs > wantMax {
		t.Fatalf("IsComparable(plainPoint) allocated %v allocs/op, want <= %v", allocs, wantMax)
	}
	if allocs := testing.AllocsPerRun(100, func() {
		if typeContainsInterface(pt) {
			t.Fatal("plainPoint must not contain interface")
		}
	}); allocs > wantMax {
		t.Fatalf("typeContainsInterface(plainPoint) allocated %v allocs/op, want <= %v", allocs, wantMax)
	}
	if allocs := testing.AllocsPerRun(100, func() {
		if typeContainsFloat(pt) {
			t.Fatal("plainPoint must not contain float")
		}
	}); allocs > wantMax {
		t.Fatalf("typeContainsFloat(plainPoint) allocated %v allocs/op, want <= %v", allocs, wantMax)
	}
}
