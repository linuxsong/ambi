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

func typePtrData(t reflect.Type) uintptr {
	ptrSize := unsafe.Sizeof(uintptr(0))
	switch t.Kind() {
	case reflect.Pointer, reflect.UnsafePointer, reflect.Chan, reflect.Func, reflect.Map, reflect.Slice, reflect.String:
		return ptrSize
	case reflect.Interface:
		return 2 * ptrSize
	case reflect.Array:
		n := t.Len()
		if n == 0 {
			return 0
		}
		elemPD := typePtrData(t.Elem())
		if elemPD == 0 {
			return 0
		}
		return uintptr(n-1)*t.Elem().Size() + elemPD
	case reflect.Struct:
		var maxEnd uintptr
		for f := range t.Fields() {
			pd := typePtrData(f.Type)
			if pd == 0 {
				continue
			}
			if end := f.Offset + pd; end > maxEnd {
				maxEnd = end
			}
		}
		return maxEnd
	default:
		return 0
	}
}

func TestRenderNodeSizePtrDataAndStaticColdNil(t *testing.T) {
	if unsafe.Sizeof(uintptr(0)) != 8 {
		t.Skip("64-bit struct size assertions only")
	}
	renderNodeSize := unsafe.Sizeof(RenderNode{})
	renderNodePtrData := typePtrData(reflect.TypeFor[RenderNode]())
	t.Logf("RenderNode: sizeof=%d B, ptrdata=%d B", renderNodeSize, renderNodePtrData)
	if renderNodeSize > 256 {
		t.Fatalf("sizeof(RenderNode) = %d, want <= 256", renderNodeSize)
	}
	if renderNodePtrData > 48 {
		t.Fatalf("ptrdata(RenderNode) = %d, want <= 48", renderNodePtrData)
	}
	if divSize := unsafe.Sizeof(DivElement{}); divSize > 416 {
		t.Fatalf("sizeof(DivElement) = %d, want <= 416", divSize)
	}
	if textSize := unsafe.Sizeof(TextElement{}); textSize > 176 {
		t.Fatalf("sizeof(TextElement) = %d, want <= 176", textSize)
	}

	semStyle := NewStyle().Background(ColorBackground).TextColor(ColorText).Width(100).Height(40).Build()
	hc := newHeadlessCore(newDefaultTestHeadlessConfig(
		Div(
			Div().Style(semStyle),
			Div().Style(semStyle),
		).Style(semStyle),
	))
	defer hc.Close()

	root := hc.win.pipeline.tree.rootNode()
	if root == nil {
		t.Fatal("root node is nil")
	}
	if root.cold != nil {
		t.Fatalf("static semantic-color root Div allocated cold block: %+v", root.cold)
	}
	if len(root.children) != 2 {
		t.Fatalf("root children = %d, want 2", len(root.children))
	}
	for i, ch := range root.children {
		if ch.cold != nil {
			t.Fatalf("static semantic-color child[%d] Div allocated cold block: %+v", i, ch.cold)
		}
	}
}
