//go:build linux && !android && (amd64 || arm64)

package x11

import (
	"encoding/binary"
	"math"
	"reflect"
	"testing"
	"unsafe"

	"github.com/linuxsong/ambi/internal/platform"
)

func TestXInputPinch(t *testing.T) {
	var words [26]uint64 // native XIGesturePinchEvent
	fields := unsafe.Slice((*byte)(unsafe.Pointer(&words[0])), int(unsafe.Sizeof(words)))
	binary.NativeEndian.PutUint32(fields[52:], 12) // source
	binary.NativeEndian.PutUint64(fields[104:], math.Float64bits(12.5))
	binary.NativeEndian.PutUint64(fields[112:], math.Float64bits(40.5))
	binary.NativeEndian.PutUint32(fields[184:], stateShift) // effective modifiers
	e := (*xiPinchEvent)(unsafe.Pointer(&words[0]))
	var r recorder
	w := window{p: &plat{scale: 2}, h: &r}
	xi := xInput{}
	send := func(event int32, scale float64) {
		binary.NativeEndian.PutUint32(fields[36:], uint32(event))
		binary.NativeEndian.PutUint64(fields[152:], math.Float64bits(scale))
		xi.dispatchPinch(&w, e)
	}
	send(xiPinchUpdate, 2) // drop updates without a begin
	send(xiPinchBegin, 1)
	send(xiPinchUpdate, 2)
	send(xiPinchUpdate, fp3232Sample(3, 0x80000000))
	send(xiPinchUpdate, fp3232Sample(3, 0x80000000)) // zero magnification delta must be dropped
	send(xiPinchUpdate, 0)
	send(xiPinchUpdate, math.NaN())
	send(xiPinchUpdate, math.Inf(1))
	send(xiPinchUpdate, 1e-40)                     // underflows float32(step - 1) to -1.0 -> Zoom == 0, must be ignored without corrupting p.scale
	binary.NativeEndian.PutUint32(fields[168:], 1) // XIGesturePinchEventCancelled
	send(xiPinchEnd, 2)
	send(xiPinchEnd, 2)
	want := []platform.ScrollEvent{
		{X: 6.25, Y: 20.25, Precise: true, Pinch: true, Mods: platform.ModShift, Phase: platform.ScrollBegin},
		{X: 6.25, Y: 20.25, Precise: true, Pinch: true, Mods: platform.ModShift, Phase: platform.ScrollUpdate, Magnify: 1},
		{X: 6.25, Y: 20.25, Precise: true, Pinch: true, Mods: platform.ModShift, Phase: platform.ScrollUpdate, Magnify: .75},
		{X: 6.25, Y: 20.25, Precise: true, Pinch: true, Mods: platform.ModShift, Phase: platform.ScrollEnd},
	}
	if !reflect.DeepEqual(r.scrolls, want) {
		t.Fatalf("pinches = %+v, want %+v", r.scrolls, want)
	}

	// Verify overflow guard when prior scale is tiny and next scale overflows float32(step-1).
	r.scrolls = nil
	send(xiPinchBegin, 1)
	xi.pinch.scale = 1e-300
	send(xiPinchUpdate, 1)
	send(xiPinchEnd, 1)
	if len(r.scrolls) != 2 || r.scrolls[0].Phase != platform.ScrollBegin || r.scrolls[1].Phase != platform.ScrollEnd {
		t.Fatalf("overflow pinch update leaked event: %+v", r.scrolls)
	}

	// Zero platform scale must safely clamp to 1 instead of producing +Inf/+NaN coordinates.
	r.scrolls = nil
	wZero := window{p: &plat{scale: 0}, h: &r}
	binary.NativeEndian.PutUint32(fields[36:], uint32(xiPinchBegin))
	xi.dispatchPinch(&wZero, e)
	if len(r.scrolls) != 1 || r.scrolls[0].X != 12.5 || r.scrolls[0].Y != 40.5 {
		t.Fatalf("zero-scale pinch = %+v", r.scrolls)
	}
	xi.pinch.end()
}
