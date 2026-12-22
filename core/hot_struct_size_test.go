package core

import (
	"reflect"
	"testing"
	"unsafe"
)

func typeContainsPointer(t reflect.Type) bool {
	switch t.Kind() {
	case reflect.Pointer, reflect.UnsafePointer, reflect.Chan, reflect.Func, reflect.Interface, reflect.Map, reflect.Slice, reflect.String:
		return true
	case reflect.Array:
		return typeContainsPointer(t.Elem())
	case reflect.Struct:
		for f := range t.Fields() {
			if typeContainsPointer(f.Type) {
				return true
			}
		}
		return false
	default:
		return false
	}
}

func TestColorSizesAndPointerFree(t *testing.T) {
	if got := unsafe.Sizeof(Color{}); got != 20 {
		t.Fatalf("sizeof(Color) = %d, want 20", got)
	}
	if got := unsafe.Sizeof(ResolvedColor{}); got != 16 {
		t.Fatalf("sizeof(ResolvedColor) = %d, want 16", got)
	}
	if typeContainsPointer(reflect.TypeFor[Color]()) {
		t.Fatal("Color must be pointer-free")
	}
	if typeContainsPointer(reflect.TypeFor[ResolvedColor]()) {
		t.Fatal("ResolvedColor must be pointer-free")
	}
}

func TestStyleHotStructSizes(t *testing.T) {
	if unsafe.Sizeof(uintptr(0)) != 8 {
		t.Skip("64-bit struct size assertions only")
	}
	if got := unsafe.Sizeof(Style{}); got != 8 {
		t.Fatalf("sizeof(Style) = %d, want 8", got)
	}
	if got := unsafe.Sizeof(StyleBuilder{}); got != 24 {
		t.Fatalf("sizeof(StyleBuilder) = %d, want 24", got)
	}
	if got := unsafe.Sizeof(styleChain{}); got != 24 {
		t.Fatalf("sizeof(styleChain) = %d, want 24", got)
	}
	if got := unsafe.Sizeof(PartStyle{}); got != 32 {
		t.Fatalf("sizeof(PartStyle) = %d, want 32", got)
	}
	if got := unsafe.Sizeof(resolvedStyle{}); got != 312 {
		t.Fatalf("sizeof(resolvedStyle) = %d, want 312", got)
	}
	if got := unsafe.Sizeof(paintRareStyle{}); got > 64 {
		t.Fatalf("sizeof(paintRareStyle) = %d, want <= 64", got)
	}
}
