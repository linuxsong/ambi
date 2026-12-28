package core

import (
	"math"
	"reflect"
)

type cmpKind uint8

const (
	cmpDirect cmpKind = iota
	cmpFloat32
	cmpFloat64
	cmpComplex64
	cmpComplex128
	cmpCompositeFloat
	cmpInterface
)

// classifyCmpKind classifies T once at construction time.
// Interface containment is strictly checked before float/complex containment so
// types such as struct{ Err error; V float64 } never enter a panicking == path.
func classifyCmpKind[T any]() cmpKind {
	return classifyType(reflect.TypeFor[T]())
}

func classifyType(t reflect.Type) cmpKind {
	if t == nil || typeContainsInterface(t) || !t.Comparable() {
		return cmpInterface
	}
	switch t.Kind() {
	case reflect.Float32:
		return cmpFloat32
	case reflect.Float64:
		return cmpFloat64
	case reflect.Complex64:
		return cmpComplex64
	case reflect.Complex128:
		return cmpComplex128
	case reflect.Struct, reflect.Array:
		if typeContainsFloat(t) {
			return cmpCompositeFloat
		}
		return cmpDirect
	default:
		return cmpDirect
	}
}

func typeContainsInterface(t reflect.Type) bool {
	switch t.Kind() {
	case reflect.Interface:
		return true
	case reflect.Array:
		return typeContainsInterface(t.Elem())
	case reflect.Struct:
		for i := range t.NumField() { //nolint:modernize // reflect.Type.Fields allocates an iterator closure on plain structs.
			f := t.Field(i)
			if f.Name == "_" {
				continue
			}
			if typeContainsInterface(f.Type) {
				return true
			}
		}
		return false
	default:
		return false
	}
}

func typeContainsFloat(t reflect.Type) bool {
	switch t.Kind() {
	case reflect.Float32, reflect.Float64, reflect.Complex64, reflect.Complex128:
		return true
	case reflect.Array:
		return typeContainsFloat(t.Elem())
	case reflect.Struct:
		for i := range t.NumField() { //nolint:modernize // reflect.Type.Fields allocates an iterator closure on plain structs.
			f := t.Field(i)
			if f.Name == "_" {
				continue
			}
			if typeContainsFloat(f.Type) {
				return true
			}
		}
		return false
	default:
		return false
	}
}

func float32Equal(a, b float32) bool {
	return a == b || (math.IsNaN(float64(a)) && math.IsNaN(float64(b)))
}

func float64Equal(a, b float64) bool {
	return a == b || (math.IsNaN(a) && math.IsNaN(b))
}

func complex64Equal(a, b complex64) bool {
	return float32Equal(real(a), real(b)) && float32Equal(imag(a), imag(b))
}

func complex128Equal(a, b complex128) bool {
	return float64Equal(real(a), real(b)) && float64Equal(imag(a), imag(b))
}

func equalWithKind[T comparable](kind cmpKind, a, b T) bool {
	if kind == cmpDirect {
		return a == b
	}
	return equalSlow(kind, a, b)
}

func equalAnyWithKind(kind cmpKind, a, b any) bool {
	switch kind {
	case cmpDirect:
		return a == b
	case cmpFloat32:
		fa, okA := a.(float32)
		fb, okB := b.(float32)
		if okA && okB {
			return float32Equal(fa, fb)
		}
		return valuesEqual(a, b)
	case cmpFloat64:
		fa, okA := a.(float64)
		fb, okB := b.(float64)
		if okA && okB {
			return float64Equal(fa, fb)
		}
		return valuesEqual(a, b)
	case cmpComplex64:
		ca, okA := a.(complex64)
		cb, okB := b.(complex64)
		if okA && okB {
			return complex64Equal(ca, cb)
		}
		return valuesEqual(a, b)
	case cmpComplex128:
		ca, okA := a.(complex128)
		cb, okB := b.(complex128)
		if okA && okB {
			return complex128Equal(ca, cb)
		}
		return valuesEqual(a, b)
	default:
		return valuesEqual(a, b)
	}
}

func containsNaNComparable[T comparable](v T) bool {
	return v != v //nolint:gocritic // dupSubExpr: v != v is the canonical Go NaN check for comparable values containing floats.
}

func equalSlow[T comparable](kind cmpKind, a, b T) bool {
	switch kind {
	case cmpDirect:
		return a == b
	case cmpFloat32, cmpFloat64:
		return a == b || (containsNaNComparable(a) && containsNaNComparable(b))
	case cmpComplex64:
		if a == b {
			return true
		}
		if !(containsNaNComparable(a) && containsNaNComparable(b)) {
			return false
		}
		ca, okA := any(a).(complex64)
		cb, okB := any(b).(complex64)
		if okA && okB {
			return complex64Equal(ca, cb)
		}
		return valuesEqual(a, b)
	case cmpComplex128:
		if a == b {
			return true
		}
		if !(containsNaNComparable(a) && containsNaNComparable(b)) {
			return false
		}
		ca, okA := any(a).(complex128)
		cb, okB := any(b).(complex128)
		if okA && okB {
			return complex128Equal(ca, cb)
		}
		return valuesEqual(a, b)
	case cmpCompositeFloat:
		if a == b {
			return true
		}
		// Only enter field-wise reflection when both sides contain NaN.
		if containsNaNComparable(a) && containsNaNComparable(b) {
			return valuesEqual(a, b)
		}
		return false
	case cmpInterface:
		return valuesEqual(a, b)
	default:
		return valuesEqual(a, b)
	}
}

// IsComparable reports whether v can be compared with Go's == operator at
// runtime without panicking. Static uncomparable types (including structs
// with uncomparable blank fields and zero-length arrays of uncomparable
// elements) return false; comparable types without interface fields return
// true with zero reflection allocations; interface-bearing values recursively
// inspect dynamic concrete values while skipping blank struct fields.
func IsComparable[T any](v T) bool {
	t := reflect.TypeFor[T]()
	if !t.Comparable() {
		return false
	}
	if !typeContainsInterface(t) {
		return true
	}
	return valueDynamicallyComparable(reflect.ValueOf(v))
}

// valuesEqual compares two arbitrary values without reflect.DeepEqual,
// treating uncomparable dynamic types as unequal without panicking and
// comparing NaN floats as equal when all other fields match.
func valuesEqual(a, b any) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	ta, tb := reflect.TypeOf(a), reflect.TypeOf(b)
	if ta != tb || !ta.Comparable() {
		return false
	}
	return safeValueEqual(reflect.ValueOf(a), reflect.ValueOf(b))
}

func safeValueEqual(a, b reflect.Value) bool {
	if !a.IsValid() || !b.IsValid() {
		return !a.IsValid() && !b.IsValid()
	}
	if a.Type() != b.Type() || !a.Type().Comparable() {
		return false
	}
	return safeComparableEqual(a, b)
}

func safeComparableEqual(a, b reflect.Value) bool {
	switch a.Kind() {
	case reflect.Bool:
		return a.Bool() == b.Bool()
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		return a.Int() == b.Int()
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64, reflect.Uintptr:
		return a.Uint() == b.Uint()
	case reflect.Float32, reflect.Float64:
		return float64Equal(a.Float(), b.Float())
	case reflect.Complex64, reflect.Complex128:
		return complex128Equal(a.Complex(), b.Complex())
	case reflect.String:
		return a.String() == b.String()
	case reflect.Pointer, reflect.Chan, reflect.UnsafePointer:
		if a.CanInterface() && b.CanInterface() {
			return a.Interface() == b.Interface()
		}
		return a.Pointer() == b.Pointer()
	case reflect.Interface:
		return safeInterfaceEqual(a, b)
	case reflect.Array:
		return safeArrayEqual(a, b)
	case reflect.Struct:
		return safeStructEqual(a, b)
	default:
		return false
	}
}

func safeInterfaceEqual(a, b reflect.Value) bool {
	aNil, bNil := a.IsNil(), b.IsNil()
	if aNil || bNil {
		return aNil && bNil
	}
	return safeValueEqual(a.Elem(), b.Elem())
}

func safeArrayEqual(a, b reflect.Value) bool {
	for i := range a.Len() {
		if !safeValueEqual(a.Index(i), b.Index(i)) {
			return false
		}
	}
	return true
}

func safeStructEqual(a, b reflect.Value) bool {
	t := a.Type()
	for i := range t.NumField() {
		if t.Field(i).Name == "_" {
			continue
		}
		if !safeValueEqual(a.Field(i), b.Field(i)) {
			return false
		}
	}
	return true
}

func valueDynamicallyComparable(rv reflect.Value) bool {
	if !rv.IsValid() {
		return true
	}
	t := rv.Type()
	if !t.Comparable() {
		return false
	}
	switch rv.Kind() {
	case reflect.Interface:
		if rv.IsNil() {
			return true
		}
		return valueDynamicallyComparable(rv.Elem())
	case reflect.Array:
		for i := range rv.Len() {
			if !valueDynamicallyComparable(rv.Index(i)) {
				return false
			}
		}
		return true
	case reflect.Struct:
		for sf, fv := range rv.Fields() {
			if sf.Name == "_" {
				continue
			}
			if !valueDynamicallyComparable(fv) {
				return false
			}
		}
		return true
	default:
		return true
	}
}

func valueContainsNaN(rv reflect.Value) bool {
	if !rv.IsValid() {
		return false
	}
	switch rv.Kind() {
	case reflect.Float32, reflect.Float64:
		return math.IsNaN(rv.Float())
	case reflect.Complex64, reflect.Complex128:
		c := rv.Complex()
		return math.IsNaN(real(c)) || math.IsNaN(imag(c))
	case reflect.Interface:
		if rv.IsNil() {
			return false
		}
		return valueContainsNaN(rv.Elem())
	case reflect.Array:
		for i := range rv.Len() {
			if valueContainsNaN(rv.Index(i)) {
				return true
			}
		}
		return false
	case reflect.Struct:
		for sf, fv := range rv.Fields() {
			if sf.Name == "_" {
				continue
			}
			if valueContainsNaN(fv) {
				return true
			}
		}
		return false
	default:
		return false
	}
}

func normalizeZeroFloat32(v float32) float32 {
	if v == 0 {
		return 0
	}
	return v
}

func normalizeZeroFloat64(v float64) float64 {
	if v == 0 {
		return 0
	}
	return v
}
