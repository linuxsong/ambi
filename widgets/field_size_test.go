package widgets

import (
	"reflect"
	"testing"
	"unsafe"
)

// TestFieldCompSize locks the field component to its props handle and the two
// relation refs; any further per-instance state must be a deliberate change.
func TestFieldCompSize(t *testing.T) {
	t.Parallel()

	typ := reflect.TypeFor[fieldComp]()
	var got []string
	for f := range typ.Fields() {
		got = append(got, f.Name+" "+f.Type.String())
	}
	want := []string{
		"props core.ReadSource[github.com/linuxsong/ambi/widgets.fieldProps]",
		"labelRef *core.Ref",
		"noteRef *core.Ref",
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("fieldComp fields = %v, want %v", got, want)
	}
	if unsafe.Sizeof(uintptr(0)) == 8 && unsafe.Sizeof(fieldComp{}) != 32 {
		t.Fatalf("sizeof(fieldComp) = %d, want 32", unsafe.Sizeof(fieldComp{}))
	}
}
