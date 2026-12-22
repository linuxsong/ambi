//go:build linux && !android && (amd64 || arm64)

package x11

import (
	"encoding/binary"
	"math"
	"reflect"
	"slices"
	"testing"
	"time"
	"unsafe"

	"github.com/ebitengine/purego"
	"github.com/linuxsong/ambi/internal/platform"
)

// libXi decodes FP3232 (signed integral part and unsigned fractional part)
// and stores XI event masks and values out of line. The fixtures use native
// byte layouts to verify the offsets at that boundary.
func fp3232Sample(integral int32, fraction uint32) float64 {
	return float64(integral) + math.Ldexp(float64(fraction), -32)
}

func TestXInputScrollValuators(t *testing.T) {
	const xiScrollPreferred = 1 << 1
	var bytes [5]uint64 // XIScrollClassInfo, naturally aligned
	fields := unsafe.Slice((*byte)(unsafe.Pointer(&bytes[0])), int(unsafe.Sizeof(bytes)))
	binary.NativeEndian.PutUint32(fields[0:], xiScrollClass)
	binary.NativeEndian.PutUint32(fields[4:], 12) // source
	binary.NativeEndian.PutUint32(fields[8:], 10) // axis beyond the first mask byte
	binary.NativeEndian.PutUint32(fields[12:], xiScrollVertical)
	binary.NativeEndian.PutUint64(fields[16:], math.Float64bits(fp3232Sample(-2, 0x80000000)))
	binary.NativeEndian.PutUint32(fields[24:], xiScrollPreferred)
	scroll := (*xiScrollInfo)(unsafe.Pointer(&bytes[0]))
	vertical := xiValuatorInfo{xiClass: xiClass{Type: xiValuatorClass}, Number: 10, Value: -1}
	d := xiDevice{axes: []xiAxis{
		{number: 4, direction: xiHorizontalAxis, increment: .5, value: 2, valid: true},
		xiLoadAxis(scroll, []*xiClass{&vertical.xiClass}),
	}}
	y := &d.axes[1]
	if scroll.Type != xiScrollClass || scroll.Source != 12 || scroll.Direction != xiScrollVertical ||
		scroll.Flags != xiScrollPreferred || y.number != 10 || !y.valid || y.increment != -1.5 {
		t.Fatalf("scroll class %+v / axis %+v", scroll, y)
	}

	mask := [...]byte{1<<0 | 1<<4, 1 << 2}
	values := [...]float64{123, fp3232Sample(2, 0x40000000), fp3232Sample(-2, 0x40000000)}
	sample := xiValuatorState{xiButtonState{int32(len(mask)), &mask[0]}, &values[0]}
	if dx, dy, seeded := d.scroll(sample); dx != 20 || dy != 20 || seeded != 0 {
		t.Fatalf("scroll changed by (%v, %v), want (20, 20)", dx, dy)
	}
	y.valid = false // next sample seeds an axis whose outside history is unknown
	values[1], values[2] = 2, 12
	if dx, dy, seeded := d.scroll(sample); dx != -20 || dy != 0 || seeded != xiVerticalAxis {
		t.Fatalf("reentering changed scroll by (%v, %v), want (-20, 0)", dx, dy)
	}
	mask[1] = 0 // no vertical update
	if dx, dy, seeded := d.scroll(sample); dx != 0 || dy != 0 || seeded != 0 || y.value != 12 {
		t.Fatalf("missing vertical valuator changed scroll by (%v, %v) / axis %+v", dx, dy, y)
	}
}

func TestXInputScrollEmulationAndPhases(t *testing.T) {
	var record recorder
	w := window{p: &plat{scale: 2}, h: &record}
	mask := byte(1 << 4)
	value := fp3232Sample(3, 0x80000000)
	e := xiDeviceEvent{
		xiPointer: xiPointer{xiHeader: xiHeader{EventType: xiMotion}, Time: 800, Source: 12, X: 50.5, Y: 42},
		Flags:     xiPointerEmulated, // a physical wheel button can become XI motion
		Valuators: xiValuatorState{xiButtonState{1, &mask}, &value},
		Mods:      xiModifiers{Effective: stateControl},
	}
	xi := xInput{devices: map[int32]*xiDevice{
		12: {precise: true, axes: []xiAxis{{number: 4, direction: xiVerticalAxis, increment: 1, value: 3, valid: true}}},
	}}
	xi.pointer(&w, &e)
	e.EventType, e.Detail = xiButtonPress, 5
	xi.pointer(&w, &e) // compatibility button for the same scroll
	e.EventType, e.Time, value = xiMotion, 949, 4
	xi.pointer(&w, &e)
	e.Time, value = 1099, 5 // 150 ms ends the first gesture and starts another
	xi.pointer(&w, &e)
	xi.gesture.end()
	e.EventType, e.Detail, e.Flags, e.Source = xiButtonPress, 5, 0, 13
	xi.pointer(&w, &e) // a wheel button without a corresponding valuator

	e.EventType, e.Time, e.Flags, e.Source, value = xiMotion, 1200, xiPointerEmulated, 12, 6
	xi.devices[12].axes[0].valid = false
	xi.pointer(&w, &e) // seeds the valuator without applying outside history
	e.EventType = xiButtonPress
	xi.pointer(&w, &e) // the compatibility button supplies the notch
	xi.gesture.end()

	// Same-ms pure X/Y XI_Motion must not clear seededAxes before the compatibility button arrives.
	e.EventType, e.Time, e.Flags, e.Source, value = xiMotion, 1300, xiPointerEmulated, 12, 7
	xi.devices[12].axes[0].valid = false
	xi.pointer(&w, &e) // seeds valuator
	e.Valuators.Length = 0
	e.X += 2
	xi.pointer(&w, &e) // pure pointer move in the same millisecond
	e.EventType, e.Detail = xiButtonPress, 5
	xi.pointer(&w, &e) // compatibility button still supplies the notch
	xi.gesture.end()
	want := []platform.ScrollEvent{
		{X: 25.25, Y: 21, DY: 20, Precise: true, Mods: platform.ModCtrl, Phase: platform.ScrollBegin},
		{X: 25.25, Y: 21, DY: 20, Precise: true, Mods: platform.ModCtrl, Phase: platform.ScrollUpdate},
		{X: 25.25, Y: 21, Precise: true, Mods: platform.ModCtrl, Phase: platform.ScrollEnd},
		{X: 25.25, Y: 21, DY: 40, Precise: true, Mods: platform.ModCtrl, Phase: platform.ScrollBegin},
		{X: 25.25, Y: 21, Precise: true, Mods: platform.ModCtrl, Phase: platform.ScrollEnd},
		{X: 25.25, Y: 21, DY: 40, Mods: platform.ModCtrl},
		{X: 25.25, Y: 21, DY: 40, Precise: true, Mods: platform.ModCtrl, Phase: platform.ScrollBegin},
		{X: 25.25, Y: 21, Precise: true, Mods: platform.ModCtrl, Phase: platform.ScrollEnd},
		{X: 26.25, Y: 21, DY: 40, Precise: true, Mods: platform.ModCtrl, Phase: platform.ScrollBegin},
		{X: 26.25, Y: 21, Precise: true, Mods: platform.ModCtrl, Phase: platform.ScrollEnd},
	}
	if !reflect.DeepEqual(record.scrolls, want) {
		t.Fatalf("scrolls = %+v, want %+v", record.scrolls, want)
	}
}

func TestXInputTouchpadProperties(t *testing.T) {
	const boolAtom = 19
	for _, tc := range []struct {
		name                  string
		typ, count, remaining uint64
		format, status        int32
		want                  bool
	}{
		{name: "integer boolean present", typ: boolAtom, count: 1, format: 8, want: true},
		{name: "missing"},
		{name: "wrong type", typ: 4, count: 1, format: 8},
		{name: "wrong format", typ: boolAtom, count: 1, format: 32},
		{name: "extra values", typ: boolAtom, count: 1, remaining: 1, format: 8},
		{name: "read error", typ: boolAtom, count: 1, format: 8, status: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var propVal byte = 1
			freed := 0
			p := plat{
				x: &xlibAPI{free: func(unsafe.Pointer) int32 { freed++; return 0 }},
				xi: &xInput{api: &xiAPI{
					getProperty: func(_ uintptr, _ int32, _ uint64, _, _ int64, _ int32, _ uint64, typ *uint64, format *int32, count, remaining *uint64, data **byte) int32 {
						*typ, *format, *count, *remaining = tc.typ, tc.format, tc.count, tc.remaining
						if data != nil && tc.want {
							*data = &propVal
						}
						return tc.status
					},
				}},
			}
			if got := p.xiBoolProperty(12, 200); got != tc.want {
				t.Fatalf("touchpad property = %v, want %v", got, tc.want)
			}
			if tc.want && freed != 1 {
				t.Fatalf("expected XFree on non-nil property data, freed=%d", freed)
			}
		})
	}
	name := []byte("xwayland-pointer:1\x00")
	if !xiXWaylandDevice(&name[0]) || xiXWaylandDevice(new(byte)) || xiXWaylandDevice(nil) {
		t.Fatal("XWayland device name was not recognized")
	}
}

func TestXInputSelectionAndCoreFallback(t *testing.T) {
	for _, tc := range []struct {
		name string
		open func() (platform.Platform, error)
		xi   bool
	}{
		{"XI2", New, true},
		{"missing libXi", func() (platform.Platform, error) {
			return newPlatform(func() *xiAPI { return nil })
		}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			runHarnessWithPlatform(t, tc.open, func(h *harness) {
				var r recorder
				var w *window
				h.do(func() {
					if (h.p.xi != nil) != tc.xi {
						t.Errorf("XI2 initialized = %v, want %v", h.p.xi != nil, tc.xi)
					}
					native, err := h.p.NewWindow(platform.WindowOptions{Width: 160, Height: 120}, &r)
					if err != nil {
						t.Error(err)
						return
					}
					w = native.(*window)
					if tc.xi && h.p.xi != nil {
						t.Logf("negotiated XI 2.%d", h.p.xi.minor)
						verifyXInputSelection(t, h.p, w.id)
					}
				})
				if w == nil {
					return
				}
				h.waitFor("mapped", func() bool { return w.isMapped() })
				x, y := h.tx.origin(w.id)
				h.tx.motion(x+40, y+40)
				h.tx.click(5)
				h.waitFor("scroll", func() bool { return len(r.scrolls) != 0 })
				h.do(func() {
					if len(r.scrolls) != 1 || r.scrolls[0].DY != scrollLine || r.scrolls[0].Precise ||
						r.scrolls[0].Phase != platform.ScrollNoPhase {
						t.Errorf("one non-precise wheel notch expected, got %+v", r.scrolls)
					}
				})
			})
		})
	}
}

func verifyXInputSelection(t *testing.T, p *plat, window uint64) {
	var getSelected func(uintptr, uint64, *int32) *xiEventMask
	lib, err := purego.Dlopen("libXi.so.6", purego.RTLD_NOW|purego.RTLD_GLOBAL)
	if err != nil {
		t.Error(err)
		return
	}
	defer purego.Dlclose(lib)
	sym, err := purego.Dlsym(lib, "XIGetSelectedEvents")
	if err != nil {
		t.Error(err)
		return
	}
	purego.RegisterFunc(&getSelected, sym)
	windowEvents := []int{xiMotion, xiButtonPress, xiButtonRelease}
	if p.xi.minor >= 2 {
		windowEvents = append(windowEvents, xiTouchBegin, xiTouchUpdate, xiTouchEnd, xiTouchOwnership)
	}
	if p.xi.minor >= 4 {
		windowEvents = append(windowEvents, xiPinchBegin, xiPinchUpdate, xiPinchEnd)
	}
	for _, tc := range []struct {
		window uint64
		device int32
		events []int
	}{
		{p.root, xiAllDevices, []int{xiHierarchyChanged}},
		{window, xiAllMasterDevices, windowEvents},
	} {
		var count int32
		selected := getSelected(p.dpy, tc.window, &count)
		if selected == nil {
			t.Errorf("no XI2 selections for window %d", tc.window)
			continue
		}
		found := false
		if count > 0 {
			for _, selection := range unsafe.Slice(selected, count) {
				if selection.Device == tc.device {
					found = true
					var mask []byte
					if selection.Mask != nil && selection.Length > 0 {
						mask = unsafe.Slice(selection.Mask, selection.Length)
					}
					for _, event := range tc.events {
						if event/8 >= len(mask) || mask[event/8]&(1<<(event%8)) == 0 {
							t.Errorf("window %d: XI2 mask %x omits event %d", tc.window, mask, event)
						}
					}
				}
			}
		}
		p.x.free(unsafe.Pointer(selected))
		if !found {
			t.Errorf("window %d: no XI2 selection for device %d", tc.window, tc.device)
		}
	}
}

func TestXInputLayouts(t *testing.T) {
	check := func(name string, got, want uintptr) {
		t.Helper()
		if got != want {
			t.Errorf("%s = %d, want %d", name, got, want)
		}
	}
	var cookie xiCookie
	var devEv xiDeviceEvent
	var mask xiEventMask
	var info xiDeviceInfo
	var val xiValuatorInfo
	var scr xiScrollInfo
	var touchCls xiTouchClassInfo
	var touchOwn xiTouchOwnershipEvent
	var pinch xiPinchEvent
	check("sizeof XGenericEventCookie", unsafe.Sizeof(cookie), 56)
	check("XGenericEventCookie.extension", unsafe.Offsetof(cookie.Extension), 32)
	check("XGenericEventCookie.evtype", unsafe.Offsetof(cookie.EventType), 36)
	check("XGenericEventCookie.cookie", unsafe.Offsetof(cookie.Cookie), 40)
	check("XGenericEventCookie.data", unsafe.Offsetof(cookie.Data), 48)
	check("sizeof XIDeviceEvent", unsafe.Sizeof(devEv), 200)
	check("XIDeviceEvent.sourceid", unsafe.Offsetof(devEv.Source), 52)
	check("XIDeviceEvent.event", unsafe.Offsetof(devEv.Event), 72)
	check("XIDeviceEvent.event_x", unsafe.Offsetof(devEv.X), 104)
	check("XIDeviceEvent.flags", unsafe.Offsetof(devEv.Flags), 120)
	check("XIDeviceEvent.valuators", unsafe.Offsetof(devEv.Valuators), 144)
	check("XIDeviceEvent.mods.effective", unsafe.Offsetof(devEv.Mods)+unsafe.Offsetof(devEv.Mods.Effective), 180)
	check("sizeof XIEventMask", unsafe.Sizeof(mask), 16)
	check("sizeof XIDeviceInfo", unsafe.Sizeof(info), 40)
	check("XIDeviceInfo.classes", unsafe.Offsetof(info.Classes), 32)
	check("sizeof XIValuatorClassInfo", unsafe.Sizeof(val), 56)
	check("XIValuatorClassInfo.value", unsafe.Offsetof(val.Value), 40)
	check("sizeof XIScrollClassInfo", unsafe.Sizeof(scr), 32)
	check("XIScrollClassInfo.increment", unsafe.Offsetof(scr.Increment), 16)
	check("sizeof XITouchClassInfo", unsafe.Sizeof(touchCls), 16)
	check("XITouchClassInfo.mode", unsafe.Offsetof(touchCls.Mode), 8)
	check("XITouchClassInfo.num_touches", unsafe.Offsetof(touchCls.NumTouches), 12)
	check("sizeof XITouchOwnershipEvent", unsafe.Sizeof(touchOwn), 96)
	check("XITouchOwnershipEvent.time", unsafe.Offsetof(touchOwn.Time), 40)
	check("XITouchOwnershipEvent.deviceid", unsafe.Offsetof(touchOwn.Device), 48)
	check("XITouchOwnershipEvent.sourceid", unsafe.Offsetof(touchOwn.Source), 52)
	check("XITouchOwnershipEvent.touchid", unsafe.Offsetof(touchOwn.TouchID), 56)
	check("XITouchOwnershipEvent.root", unsafe.Offsetof(touchOwn.Root), 64)
	check("XITouchOwnershipEvent.event", unsafe.Offsetof(touchOwn.Event), 72)
	check("XITouchOwnershipEvent.child", unsafe.Offsetof(touchOwn.Child), 80)
	check("XITouchOwnershipEvent.flags", unsafe.Offsetof(touchOwn.Flags), 88)
	check("sizeof XIGesturePinchEvent", unsafe.Sizeof(pinch), 208)
	check("XIGesturePinchEvent.scale", unsafe.Offsetof(pinch.Scale), 152)
	check("XIGesturePinchEvent.flags", unsafe.Offsetof(pinch.Flags), 168)
	check("XIGesturePinchEvent.mods.effective", unsafe.Offsetof(pinch.Mods)+unsafe.Offsetof(pinch.Mods.Effective), 184)
}

func TestXInputInitFallbacks(t *testing.T) {
	newStubXlib := func(hasXI, hasXWayland bool) *xlibAPI {
		return &xlibAPI{
			queryExtension: func(_ uintptr, name string, opcode, eventBase, errorBase *int32) int32 {
				switch name {
				case "XInputExtension":
					if !hasXI {
						return 0
					}
					*opcode, *eventBase, *errorBase = 131, 66, 128
					return 1
				case "XWAYLAND":
					if hasXWayland {
						return 1
					}
					return 0
				}
				return 0
			},
			internAtom: func(_ uintptr, name string, onlyIfExists int32) uint64 {
				if name == "Abs MT Pressure" {
					if onlyIfExists != 0 {
						t.Errorf("Abs MT Pressure must be interned with onlyIfExists=0, got %d", onlyIfExists)
					}
					return 401
				}
				for i, prop := range xiTouchpadProperties {
					if prop == name {
						return uint64(300 + i)
					}
				}
				return 0
			},
		}
	}

	t.Run("nil api", func(t *testing.T) {
		p := &plat{x: newStubXlib(true, false)}
		p.initXInput(nil)
		if p.xi != nil {
			t.Fatal("expected xi == nil for nil api")
		}
	})

	t.Run("missing extension", func(t *testing.T) {
		p := &plat{x: newStubXlib(false, false)}
		p.initXInput(&xiAPI{})
		if p.xi != nil {
			t.Fatal("expected xi == nil without XInputExtension")
		}
	})

	for _, tc := range []struct {
		name         string
		status       int32
		major, minor int32
	}{
		{"queryVersion error", 1, 2, 4},
		{"major mismatch", 0, 1, 9},
		{"version below 2.1", 0, 2, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := &plat{x: newStubXlib(true, false)}
			p.initXInput(&xiAPI{
				queryVersion: func(_ uintptr, major, minor *int32) int32 {
					*major, *minor = tc.major, tc.minor
					return tc.status
				},
			})
			if p.xi != nil {
				t.Fatalf("expected xi == nil for %s", tc.name)
			}
		})
	}

	t.Run("root selection rejected", func(t *testing.T) {
		p := &plat{x: newStubXlib(true, false), root: 1}
		p.initXInput(&xiAPI{
			queryVersion: func(_ uintptr, major, minor *int32) int32 {
				*major, *minor = 2, 4
				return 0
			},
			selectEvents: func(_ uintptr, _ uint64, _ *xiEventMask, _ int32) int32 { return 1 },
		})
		if p.xi != nil {
			t.Fatal("expected xi == nil when root selection fails")
		}
	})

	t.Run("XI 2.1 with XWayland skips pinch selection", func(t *testing.T) {
		var windowMasks [][]byte
		p := &plat{x: newStubXlib(true, true), root: 1}
		p.initXInput(&xiAPI{
			queryVersion: func(_ uintptr, major, minor *int32) int32 {
				*major, *minor = 2, 1
				return 0
			},
			selectEvents: func(_ uintptr, win uint64, mask *xiEventMask, _ int32) int32 {
				if win != p.root {
					windowMasks = append(windowMasks, append([]byte(nil), unsafe.Slice(mask.Mask, mask.Length)...))
				}
				return 0
			},
			queryDevice: func(_ uintptr, _ int32, count *int32) *xiDeviceInfo {
				*count = 0
				return nil
			},
		})
		if p.xi == nil || !p.xi.xwayland || p.xi.minor != 1 {
			t.Fatalf("unexpected xi state: %+v", p.xi)
		}
		p.xi.selectWindow(0, 42, nil)
		if len(windowMasks) != 1 || xiMaskHasAll(windowMasks[0], []int{xiTouchBegin}) || xiMaskHasAll(windowMasks[0], []int{xiPinchBegin}) {
			t.Fatalf("XI 2.1 selectWindow masks = %x, expected single mouse-only mask", windowMasks)
		}
		if p.xi.touch.isSelected(42) {
			t.Fatal("XI 2.1 must not mark touch selected")
		}
	})

	t.Run("XI 2.2 selects scroll then touch", func(t *testing.T) {
		var windowMasks [][]byte
		p := &plat{x: newStubXlib(true, false), root: 1}
		p.initXInput(&xiAPI{
			queryVersion: func(_ uintptr, major, minor *int32) int32 {
				*major, *minor = 2, 2
				return 0
			},
			selectEvents: func(_ uintptr, win uint64, mask *xiEventMask, _ int32) int32 {
				if win != p.root {
					windowMasks = append(windowMasks, append([]byte(nil), unsafe.Slice(mask.Mask, mask.Length)...))
				}
				return 0
			},
			queryDevice: func(_ uintptr, _ int32, count *int32) *xiDeviceInfo {
				*count = 0
				return nil
			},
		})
		if p.xi == nil || p.xi.minor != 2 || p.xi.pressureAtom != 401 {
			t.Fatalf("unexpected xi state: %+v", p.xi)
		}
		p.xi.selectWindow(0, 42, nil)
		touchEvents := []int{xiTouchBegin, xiTouchUpdate, xiTouchEnd, xiTouchOwnership}
		if len(windowMasks) != 2 || !xiMaskHasAll(windowMasks[1], touchEvents) || xiMaskHasAll(windowMasks[1], []int{xiPinchBegin}) {
			t.Fatalf("XI 2.2 selectWindow masks = %x, expected mouse then touch without pinch", windowMasks)
		}
		if !p.xi.touch.isSelected(42) {
			t.Fatal("XI 2.2 must mark touch selected")
		}
	})

	t.Run("XI 2.4 selects scroll then touch then pinch", func(t *testing.T) {
		var windowMasks [][]byte
		p := &plat{x: newStubXlib(true, false), root: 1}
		p.initXInput(&xiAPI{
			queryVersion: func(_ uintptr, major, minor *int32) int32 {
				*major, *minor = 2, 4
				return 0
			},
			selectEvents: func(_ uintptr, win uint64, mask *xiEventMask, _ int32) int32 {
				if win != p.root {
					windowMasks = append(windowMasks, append([]byte(nil), unsafe.Slice(mask.Mask, mask.Length)...))
				}
				return 0
			},
			queryDevice: func(_ uintptr, _ int32, count *int32) *xiDeviceInfo {
				*count = 0
				return nil
			},
		})
		if p.xi == nil || p.xi.xwayland || p.xi.minor != 4 || p.xi.pressureAtom != 401 {
			t.Fatalf("unexpected xi state: %+v", p.xi)
		}
		p.xi.selectWindow(0, 42, nil)
		touchEvents := []int{xiTouchBegin, xiTouchUpdate, xiTouchEnd, xiTouchOwnership}
		pinchEvents := []int{xiPinchBegin, xiPinchUpdate, xiPinchEnd}
		if len(windowMasks) != 3 || !xiMaskHasAll(windowMasks[1], touchEvents) || !xiMaskHasAll(windowMasks[2], append(touchEvents, pinchEvents...)) {
			t.Fatalf("XI 2.4 selectWindow masks = %x, expected mouse -> touch -> touch+pinch", windowMasks)
		}
		if !p.xi.touch.isSelected(42) {
			t.Fatal("XI 2.4 must mark touch selected")
		}
		if p.xi.selectEvents(0, 42, xiAllMasterDevices, -1, 99) || len(windowMasks) != 3 {
			t.Fatalf("out-of-range events should not send empty mask: masks=%x", windowMasks)
		}
	})

	t.Run("XI 2.4 server rejects touch mask asynchronously", func(t *testing.T) {
		var windowMasks [][]byte
		var selectedMask [4]byte
		selectedMask[xiMotion/8] |= 1 << (xiMotion % 8)
		selectedMask[xiButtonPress/8] |= 1 << (xiButtonPress % 8)
		selectedMask[xiButtonRelease/8] |= 1 << (xiButtonRelease % 8)
		selected := []xiEventMask{
			{Device: xiAllDevices, Length: int32(len(selectedMask)), Mask: &selectedMask[0]},
			{Device: xiAllMasterDevices, Length: int32(len(selectedMask)), Mask: &selectedMask[0]},
		}
		freed := 0
		p := &plat{x: newStubXlib(true, false), root: 1}
		p.initXInput(&xiAPI{
			queryVersion: func(_ uintptr, major, minor *int32) int32 {
				*major, *minor = 2, 4
				return 0
			},
			selectEvents: func(_ uintptr, win uint64, mask *xiEventMask, _ int32) int32 {
				if win != p.root {
					windowMasks = append(windowMasks, append([]byte(nil), unsafe.Slice(mask.Mask, mask.Length)...))
				}
				return 0
			},
			getSelectedEvents: func(_ uintptr, _ uint64, count *int32) *xiEventMask {
				*count = int32(len(selected))
				return &selected[0]
			},
			queryDevice: func(_ uintptr, _ int32, count *int32) *xiDeviceInfo {
				*count = 0
				return nil
			},
		})
		p.xi.selectWindow(0, 42, func(unsafe.Pointer) int32 { freed++; return 0 })
		if freed != 1 {
			t.Fatalf("expected XFree once on getSelectedEvents buffer, got %d", freed)
		}
		if p.xi.touch.isSelected(42) {
			t.Fatal("rejected touch mask must not mark window selected")
		}
		mouseEvents := []int{xiMotion, xiButtonPress, xiButtonRelease}
		pinchEvents := []int{xiPinchBegin, xiPinchUpdate, xiPinchEnd}
		if len(windowMasks) != 4 ||
			!xiMaskHasAll(windowMasks[2], mouseEvents) || xiMaskHasAll(windowMasks[2], []int{xiTouchBegin}) ||
			!xiMaskHasAll(windowMasks[3], append(slices.Clone(mouseEvents), pinchEvents...)) || xiMaskHasAll(windowMasks[3], []int{xiTouchBegin}) {
			t.Fatalf("XI 2.4 fallback masks = %x, expected mouse -> withTouch -> mouse -> mouse+pinch without touch", windowMasks)
		}
		// Verify nil return, non-positive count, and non-zero dpy without getSelectedEvents stub fail closed.
		p.xi.api.getSelectedEvents = func(_ uintptr, _ uint64, count *int32) *xiEventMask {
			*count = 0
			return nil
		}
		if p.xi.touchSelectionAccepted(0, 42, nil) {
			t.Fatal("nil getSelectedEvents must fail closed")
		}
		p.xi.api.getSelectedEvents = func(_ uintptr, _ uint64, count *int32) *xiEventMask {
			*count = 0
			return &selected[0]
		}
		if p.xi.touchSelectionAccepted(0, 42, func(unsafe.Pointer) int32 { freed++; return 0 }) || freed != 2 {
			t.Fatalf("zero count must fail closed and free buffer, freed=%d", freed)
		}
		var fullTouchMask [4]byte
		for _, ev := range []int{xiTouchBegin, xiTouchUpdate, xiTouchEnd, xiTouchOwnership} {
			fullTouchMask[ev/8] |= 1 << (ev % 8)
		}
		accepted := []xiEventMask{{Device: xiAllMasterDevices, Length: int32(len(fullTouchMask)), Mask: &fullTouchMask[0]}}
		p.xi.api.getSelectedEvents = func(_ uintptr, _ uint64, count *int32) *xiEventMask {
			*count = int32(len(accepted))
			return &accepted[0]
		}
		if !p.xi.touchSelectionAccepted(0, 42, func(unsafe.Pointer) int32 { freed++; return 0 }) || freed != 3 {
			t.Fatalf("full touch mask must be accepted and freed, freed=%d", freed)
		}
		p.xi.api.getSelectedEvents = nil
		if p.xi.touchSelectionAccepted(1, 42, nil) {
			t.Fatal("real display without getSelectedEvents must fail closed")
		}
	})

	t.Run("XI 2.2 server rejects touch mask resets to mouse", func(t *testing.T) {
		var windowMasks [][]byte
		p := &plat{x: newStubXlib(true, false), root: 1}
		p.initXInput(&xiAPI{
			queryVersion: func(_ uintptr, major, minor *int32) int32 {
				*major, *minor = 2, 2
				return 0
			},
			selectEvents: func(_ uintptr, win uint64, mask *xiEventMask, _ int32) int32 {
				if win != p.root {
					windowMasks = append(windowMasks, append([]byte(nil), unsafe.Slice(mask.Mask, mask.Length)...))
				}
				return 0
			},
			getSelectedEvents: func(_ uintptr, _ uint64, count *int32) *xiEventMask {
				*count = 0
				return nil
			},
			queryDevice: func(_ uintptr, _ int32, count *int32) *xiDeviceInfo {
				*count = 0
				return nil
			},
		})
		p.xi.selectWindow(0, 42, nil)
		if p.xi.touch.isSelected(42) {
			t.Fatal("rejected touch mask must not mark XI 2.2 window selected")
		}
		mouseEvents := []int{xiMotion, xiButtonPress, xiButtonRelease}
		if len(windowMasks) != 3 ||
			!xiMaskHasAll(windowMasks[1], []int{xiTouchBegin, xiTouchUpdate, xiTouchEnd, xiTouchOwnership}) ||
			!xiMaskHasAll(windowMasks[2], mouseEvents) ||
			xiMaskHasAll(windowMasks[2], []int{xiTouchBegin}) ||
			xiMaskHasAll(windowMasks[2], []int{xiPinchBegin}) {
			t.Fatalf("XI 2.2 fallback masks = %x, expected mouse -> withTouch -> mouse", windowMasks)
		}
	})
}

func TestXInputHierarchyAndMultiDevice(t *testing.T) {
	var r recorder
	w := &window{id: 77, h: &r}
	p := &plat{
		scale:   1,
		windows: map[uint64]*window{77: w},
	}
	w.p = p

	const opcode = 131
	freedDevices := 0
	freedCookies := 0
	xlib := &xlibAPI{
		getEventData: func(_ uintptr, cookie *xiCookie) int32 {
			if cookie.Cookie == 0 {
				return 0
			}
			return 1
		},
		freeEventData: func(_ uintptr, cookie *xiCookie) {
			freedCookies++
			cookie.Data = nil
		},
	}
	p.x = xlib

	tpName := []byte("SynPS/2 Synaptics TouchPad\x00")
	xwName := []byte("xwayland-pointer:10\x00")
	shortName := []byte("xway\x00")
	mouseName := []byte("USB Mouse\x00")

	tpScrollV := xiScrollInfo{xiClass: xiClass{Type: xiScrollClass}, Number: 3, Direction: xiScrollVertical, Increment: 15}
	tpValV := xiValuatorInfo{xiClass: xiClass{Type: xiValuatorClass}, Number: 3, Value: 100}
	tpBadDir := xiScrollInfo{xiClass: xiClass{Type: xiScrollClass}, Number: 4, Direction: 99, Increment: 1}
	tpNaNInc := xiScrollInfo{xiClass: xiClass{Type: xiScrollClass}, Number: 5, Direction: xiScrollHorizontal, Increment: math.NaN()}
	tpNaNVal := xiValuatorInfo{xiClass: xiClass{Type: xiValuatorClass}, Number: 6, Value: math.NaN()}
	tpScrollH := xiScrollInfo{xiClass: xiClass{Type: xiScrollClass}, Number: 6, Direction: xiScrollHorizontal, Increment: 10}
	tpClasses := []*xiClass{
		nil,
		(*xiClass)(unsafe.Pointer(&tpScrollV)),
		(*xiClass)(unsafe.Pointer(&tpValV)),
		(*xiClass)(unsafe.Pointer(&tpBadDir)),
		(*xiClass)(unsafe.Pointer(&tpNaNInc)),
		(*xiClass)(unsafe.Pointer(&tpNaNVal)),
		(*xiClass)(unsafe.Pointer(&tpScrollH)),
	}
	mouseScrollV := xiScrollInfo{xiClass: xiClass{Type: xiScrollClass}, Number: 2, Direction: xiScrollVertical, Increment: 1}
	mouseClasses := []*xiClass{(*xiClass)(unsafe.Pointer(&mouseScrollV))}

	phase := 0
	listPhase1 := []xiDeviceInfo{
		{ID: 1, Use: 1, Enabled: 1},                                // master device: ignored
		{ID: 2, Use: xiSlavePointer, Enabled: 0},                   // disabled: ignored
		{ID: 3, Use: xiSlavePointer, Enabled: 1, Name: &xwName[0]}, // XWayland device: not precise even with property
		{ID: 4, Use: xiSlavePointer, Enabled: 1, Name: &tpName[0], ClassCount: int32(len(tpClasses)), Classes: &tpClasses[0]},
		{ID: 5, Use: xiSlavePointer, Enabled: 1, Name: &shortName[0], ClassCount: 0, Classes: nil},
	}
	listPhase2 := []xiDeviceInfo{
		{ID: 6, Use: xiSlavePointer, Enabled: 1, Name: &mouseName[0], ClassCount: int32(len(mouseClasses)), Classes: &mouseClasses[0]},
	}

	p.xi = &xInput{
		opcode:     opcode,
		properties: [3]uint64{301, 0, 303},
		api: &xiAPI{
			queryDevice: func(_ uintptr, _ int32, count *int32) *xiDeviceInfo {
				switch phase {
				case 0:
					*count = int32(len(listPhase1))
					return &listPhase1[0]
				case 1:
					*count = int32(len(listPhase2))
					return &listPhase2[0]
				default:
					*count = -1 // malformed count must not panic and still freeDeviceInfo
					return &listPhase2[0]
				}
			},
			freeDeviceInfo: func(*xiDeviceInfo) { freedDevices++ },
			getProperty: func(_ uintptr, device int32, atom uint64, _, _ int64, _ int32, _ uint64, typ *uint64, format *int32, count, after *uint64, _ **byte) int32 {
				if device == 4 && atom == 301 {
					*typ, *format, *count, *after = 19, 8, 1, 0
					return 0
				}
				return 1
			},
		},
	}

	p.refreshXInputDevices()
	if len(p.xi.devices) != 3 {
		t.Fatalf("devices len = %d, want 3", len(p.xi.devices))
	}
	if p.xi.devices[3].precise {
		t.Fatal("XWayland device must not be marked precise")
	}
	tp := p.xi.devices[4]
	if !tp.precise || len(tp.axes) != 2 || !tp.axes[0].valid || tp.axes[0].value != 100 || tp.axes[1].valid {
		t.Fatalf("unexpected touchpad device: %+v", tp)
	}
	if p.xiBoolProperty(4, 0) {
		t.Fatal("zero atom must return false")
	}

	// Start active scroll and pinch gestures, then deliver XI_HierarchyChanged via dispatchXInput.
	scrollEv := xiDeviceEvent{
		xiPointer: xiPointer{xiHeader: xiHeader{EventType: xiMotion}, Time: 100, Source: 4, Event: 77, X: 10, Y: 20},
	}
	p.xi.scroll(w, &scrollEv, 0, 5, true)
	p.xi.pinch = xiPinch{window: w, source: 4, scale: 1, event: platform.ScrollEvent{Pinch: true, Precise: true}}

	phase = 1
	var rawEv xEvent
	cookie := eventAs[xiCookie](&rawEv)
	cookie.Type = evGeneric
	cookie.Extension = opcode
	cookie.EventType = xiHierarchyChanged
	cookie.Cookie = 1
	p.dispatchXInput(&rawEv)

	if freedCookies != 1 || freedDevices != 2 {
		t.Fatalf("freedCookies=%d freedDevices=%d, want 1 and 2", freedCookies, freedDevices)
	}
	if p.xi.gesture.window != nil || p.xi.pinch.window != nil {
		t.Fatal("hierarchy change must end active gestures")
	}
	if len(r.scrolls) != 3 || r.scrolls[1].Phase != platform.ScrollEnd || r.scrolls[2].Phase != platform.ScrollEnd || !r.scrolls[2].Pinch {
		t.Fatalf("expected both scroll and pinch end on hierarchy change, got %+v", r.scrolls)
	}
	if _, ok := p.xi.devices[4]; ok || p.xi.devices[6] == nil || p.xi.devices[6].precise {
		t.Fatalf("devices not refreshed after hierarchy change: %+v", p.xi.devices)
	}

	// Guard malformed generic events: wrong extension, getEventData=0, nil Cookie.Data, negative queryDevice count,
	// plus valid device button/motion and pinch cookies dispatched through dispatchXInput.
	motionData := xiDeviceEvent{xiPointer: xiPointer{xiHeader: xiHeader{EventType: xiButtonPress}, Time: 120, Source: 6, Detail: 1, Event: 77, X: 14, Y: 18}}
	cookie.EventType = xiButtonPress
	cookie.Data = unsafe.Pointer(&motionData)
	p.dispatchXInput(&rawEv)
	motionData.EventType = xiButtonRelease
	cookie.EventType = xiButtonRelease
	cookie.Data = unsafe.Pointer(&motionData)
	p.dispatchXInput(&rawEv)
	pinchData := xiPinchEvent{xiPointer: xiPointer{xiHeader: xiHeader{EventType: xiPinchBegin}, Time: 130, Source: 6, Event: 77, X: 14, Y: 18}}
	cookie.EventType = xiPinchBegin
	cookie.Data = unsafe.Pointer(&pinchData)
	p.dispatchXInput(&rawEv)
	pinchData.EventType = xiPinchEnd
	cookie.EventType = xiPinchEnd
	cookie.Data = unsafe.Pointer(&pinchData)
	p.dispatchXInput(&rawEv)
	if len(r.pointers) != 2 || r.pointers[0].Phase != platform.PointerDown || r.pointers[1].Phase != platform.PointerUp {
		t.Fatalf("dispatched button events = %+v", r.pointers)
	}
	if len(r.scrolls) != 5 || r.scrolls[3].Phase != platform.ScrollBegin || r.scrolls[4].Phase != platform.ScrollEnd {
		t.Fatalf("dispatched pinch events = %+v", r.scrolls)
	}

	cookie.Extension = opcode + 1
	p.dispatchXInput(&rawEv)
	cookie.Extension = opcode
	cookie.Cookie = 0
	p.dispatchXInput(&rawEv)
	cookie.Cookie = 1
	cookie.EventType = xiMotion
	cookie.Data = nil
	p.dispatchXInput(&rawEv)
	cookie.EventType = xiPinchBegin
	cookie.Data = nil
	p.dispatchXInput(&rawEv)
	phase = 2
	p.refreshXInputDevices()
	if freedCookies != 7 || freedDevices != 3 {
		t.Fatalf("unexpected cleanup counts: freedCookies=%d freedDevices=%d", freedCookies, freedDevices)
	}
}

func TestXInputValuatorResetAndAbnormalValues(t *testing.T) {
	var r recorder
	w := window{p: &plat{scale: 1}, h: &r}
	mask := byte(1 << 2)
	value := 10.0
	e := xiDeviceEvent{
		xiPointer: xiPointer{xiHeader: xiHeader{EventType: xiMotion}, Time: 500, Source: 1, X: 10, Y: 20},
		Flags:     xiPointerEmulated,
		Valuators: xiValuatorState{xiButtonState{1, &mask}, &value},
	}
	xi := xInput{devices: map[int32]*xiDevice{
		1: {axes: []xiAxis{{number: 2, direction: xiVerticalAxis, increment: 1, value: 10, valid: true}}},
	}}

	// Normal step (+1 notch -> +40)
	value = 11
	xi.pointer(&w, &e)

	// Huge valuator jump (+500 notches > xiMaxScrollSteps) must re-seed instead of scrolling 20000 px.
	e.Time, value = 510, 511
	xi.pointer(&w, &e)
	// Same-timestamp compatibility button supplies the notch; duplicate button in the same ms is suppressed.
	e.EventType, e.Detail = xiButtonPress, 5
	xi.pointer(&w, &e)
	xi.pointer(&w, &e)

	// Negative huge jump (-400 notches) must also re-seed.
	e.EventType, e.Time, value = xiMotion, 520, 111
	xi.pointer(&w, &e)

	// Normal step from the new baseline (111 -> 112 -> +40).
	e.Time, value = 530, 112
	xi.pointer(&w, &e)

	// NaN and Inf samples invalidate the axis without emitting NaN/Inf deltas, then next finite value re-seeds.
	e.Time, value = 540, math.NaN()
	xi.pointer(&w, &e)
	if xi.devices[1].axes[0].valid {
		t.Fatal("NaN sample must invalidate axis")
	}
	e.Time, value = 550, math.Inf(1)
	xi.pointer(&w, &e)
	e.Time, value = 560, 200
	xi.pointer(&w, &e) // re-seeds to 200
	e.Time, value = 570, 201
	xi.pointer(&w, &e) // +40

	want := []platform.ScrollEvent{
		{X: 10, Y: 20, DY: scrollLine},
		{X: 10, Y: 20, DY: scrollLine},
		{X: 10, Y: 20, DY: scrollLine},
		{X: 10, Y: 20, DY: scrollLine},
	}
	if !reflect.DeepEqual(r.scrolls, want) {
		t.Fatalf("scrolls = %+v, want %+v", r.scrolls, want)
	}

	// Invalid axis number / mismatched values slice length must return safely.
	badAxis := xiAxis{number: -1, increment: 1, valid: true}
	if dx, seeded := badAxis.delta([]byte{0xff}, []float64{1}); dx != 0 || seeded {
		t.Fatalf("negative axis returned (%v, %v)", dx, seeded)
	}
	shortAxis := xiAxis{number: 1, increment: 1, valid: true}
	if dx, seeded := shortAxis.delta([]byte{0xff}, []float64{1}); dx != 0 || seeded {
		t.Fatalf("short values slice returned (%v, %v)", dx, seeded)
	}
}

type closeOnScrollHandler struct {
	*recorder
	onScroll func()
}

func (h *closeOnScrollHandler) Scroll(e platform.ScrollEvent) {
	h.recorder.Scroll(e)
	if h.onScroll != nil {
		h.onScroll()
	}
}

func TestXInputGestureLifecycleAndClose(t *testing.T) {
	var r recorder
	w := &window{id: 1, h: &r}
	pendingCalls := 0
	p := &plat{
		scale:   2,
		windows: map[uint64]*window{1: w},
		order:   []*window{w},
		x: &xlibAPI{
			pending: func(uintptr) int32 {
				pendingCalls++
				if pendingCalls >= 2 {
					return 1 // exit iterate() before ppoll wait
				}
				return 0
			},
			eventsQueued:   func(uintptr, int32) int32 { return 0 },
			defaultScreen:  func(uintptr) int32 { return 0 },
			withdrawWindow: func(uintptr, uint64, int32) int32 { return 1 },
			unmapWindow:    func(uintptr, uint64) int32 { return 1 },
			destroyWindow:  func(uintptr, uint64) int32 { return 1 },
			flush:          func(uintptr) int32 { return 1 },
			freeCursor:     func(uintptr, uint64) int32 { return 1 },
		},
		xi: &xInput{},
	}
	w.p = p
	xi := p.xi

	// 1. PinchBegin ends an active scroll gesture first.
	eScroll := xiDeviceEvent{xiPointer: xiPointer{Time: 10, Source: 4, X: 20, Y: 40}}
	xi.scroll(w, &eScroll, 0, 5, true)
	pinchEv := xiPinchEvent{xiPointer: xiPointer{xiHeader: xiHeader{EventType: xiPinchBegin}, Source: 4, X: 20, Y: 40}}
	xi.dispatchPinch(w, &pinchEv)
	if len(r.scrolls) != 3 || r.scrolls[1].Phase != platform.ScrollEnd || r.scrolls[2].Phase != platform.ScrollBegin || !r.scrolls[2].Pinch {
		t.Fatalf("PinchBegin did not end scroll gesture: %+v", r.scrolls)
	}

	// 2. UnmapNotify and Hide end gestures idempotently.
	var unmapEv xEvent
	eventAs[xAnyEvent](&unmapEv).Type = evUnmapNotify
	w.handle(&unmapEv)
	w.Hide()
	if !w.hidden || len(r.scrolls) != 4 || r.scrolls[3].Phase != platform.ScrollEnd || !r.scrolls[3].Pinch {
		t.Fatalf("Unmap/Hide gesture lifecycle = %+v", r.scrolls)
	}

	// 3. Expired deadline triggers ScrollEnd inside iterate() without blocking.
	w.hidden = false
	xi.scroll(w, &eScroll, 0, 8, true)
	xi.gesture.deadline = time.Now().Add(-time.Millisecond)
	p.iterate()
	if xi.gesture.window != nil || !xi.gesture.deadline.IsZero() || r.scrolls[len(r.scrolls)-1].Phase != platform.ScrollEnd {
		t.Fatalf("iterate() did not flush expired scroll gesture: %+v", r.scrolls)
	}

	// 4. TrayPanel HidePanel ends active gestures on the panel window.
	var tr recorder
	tp := &trayPanel{window: &window{id: 3, p: p, h: &tr}}
	xi.scroll(tp.window, &eScroll, 0, 4, true)
	tp.HidePanel()
	if !tp.hidden || len(tr.scrolls) != 2 || tr.scrolls[1].Phase != platform.ScrollEnd || xi.gesture.window != nil {
		t.Fatalf("trayPanel HidePanel gesture lifecycle = %+v", tr.scrolls)
	}

	// 5. Re-entrant window Close inside Scroll handler must not double-send ScrollEnd.
	var r2 recorder
	var w2 *window
	ch := &closeOnScrollHandler{
		recorder: &r2,
		onScroll: func() {
			if w2 != nil && !w2.closed {
				w2.Close()
			}
		},
	}
	w2 = &window{id: 2, p: p, h: ch}
	p.windows[2] = w2
	p.order = append(p.order, w2)
	xi.scroll(w2, &eScroll, 0, 5, true)
	if !w2.closed || len(r2.scrolls) != 1 || xi.gesture.window != nil {
		t.Fatalf("reentrant close = closed:%v scrolls:%+v gesture:%+v", w2.closed, r2.scrolls, xi.gesture)
	}

	// 6. Hidden windows/panels ignore incoming scroll/pinch without starting a gesture,
	// setting a deadline, or ending another visible window's active scroll or pinch gesture.
	w.hidden = true
	tp.hidden = false
	xi.scroll(tp.window, &eScroll, 0, 3, true)
	beforeHidden := len(r.scrolls)
	xi.scroll(w, &eScroll, 0, 5, true)
	xi.dispatchPinch(w, &pinchEv)
	if len(r.scrolls) != beforeHidden || xi.gesture.window != tp.window || xi.pinch.window != nil {
		t.Fatalf("hidden window disturbed gestures: scrolls=%+v gesture=%+v pinch=%+v", r.scrolls[beforeHidden:], xi.gesture, xi.pinch)
	}
	tp.HidePanel()
	if xi.gesture.window != nil || !xi.gesture.deadline.IsZero() {
		t.Fatalf("expected gesture cleared after HidePanel: %+v", xi.gesture)
	}
	tp.hidden = false
	xi.dispatchPinch(tp.window, &pinchEv)
	xi.scroll(w, &eScroll, 0, 5, true)
	xi.dispatchPinch(w, &pinchEv)
	if len(r.scrolls) != beforeHidden || xi.pinch.window != tp.window {
		t.Fatalf("hidden window disturbed visible pinch: scrolls=%+v pinch=%+v", r.scrolls[beforeHidden:], xi.pinch)
	}
	tp.HidePanel()
	if xi.pinch.window != nil {
		t.Fatalf("expected pinch cleared after HidePanel: %+v", xi.pinch)
	}
	w.hidden = false
	xi.dispatchPinch(w, &pinchEv)
	w.hidden = true
	pinchUpdate := xiPinchEvent{xiPointer: xiPointer{xiHeader: xiHeader{EventType: xiPinchUpdate}, Source: 4, X: 20, Y: 40}, Scale: 1.5}
	xi.dispatchPinch(w, &pinchUpdate)
	if xi.pinch.window != nil || r.scrolls[len(r.scrolls)-1].Phase != platform.ScrollEnd {
		t.Fatalf("hidden window pinch update did not end gesture cleanly: %+v", r.scrolls)
	}
	// 1) Re-entrant Close during xi.scroll -> g.end() must not invoke w.h.Scroll or re-arm *g.
	var rScrollReenter recorder
	var w3 *window
	w3 = &window{id: 5, p: p, h: &closeOnScrollHandler{
		recorder: &rScrollReenter,
		onScroll: func() {
			if len(rScrollReenter.scrolls) >= 2 && w3 != nil && !w3.closed {
				w3.Close()
			}
		},
	}}
	p.windows[5] = w3
	p.order = append(p.order, w3)
	xi.scroll(w3, &eScroll, 0, 5, true)
	eScrollDifferentSource := xiDeviceEvent{xiPointer: xiPointer{Time: 20, Source: 9, X: 20, Y: 40}}
	xi.scroll(w3, &eScrollDifferentSource, 0, 7, true)
	if !w3.closed || len(rScrollReenter.scrolls) != 2 || rScrollReenter.scrolls[1].Phase != platform.ScrollEnd || xi.gesture.window != nil {
		t.Fatalf("reentrant close during scroll g.end() = closed:%v scrolls:%+v gesture:%+v", w3.closed, rScrollReenter.scrolls, xi.gesture)
	}

	// 2) Re-entrant Close during xiPinchBegin -> xi.gesture.end() must not end another visible window's active pinch.
	var rPinchFromScroll recorder
	var w4 *window
	w4 = &window{id: 6, p: p, h: &closeOnScrollHandler{
		recorder: &rPinchFromScroll,
		onScroll: func() {
			if len(rPinchFromScroll.scrolls) >= 2 && w4 != nil && !w4.closed {
				w4.Close()
			}
		},
	}}
	p.windows[6] = w4
	p.order = append(p.order, w4)
	tp.hidden = false
	xi.dispatchPinch(tp.window, &pinchEv)
	beforePanelPinch := len(tr.scrolls)
	xi.scroll(w4, &eScroll, 0, 5, true)
	xi.dispatchPinch(w4, &pinchEv)
	if !w4.closed || len(rPinchFromScroll.scrolls) != 2 || rPinchFromScroll.scrolls[1].Phase != platform.ScrollEnd ||
		len(tr.scrolls) != beforePanelPinch || xi.gesture.window != nil || xi.pinch.window != tp.window {
		t.Fatalf("reentrant close during pinch begin gesture.end() disturbed pinch = closed:%v scrolls:%+v tr:%+v gesture:%+v pinch:%+v",
			w4.closed, rPinchFromScroll.scrolls, tr.scrolls[beforePanelPinch:], xi.gesture, xi.pinch)
	}
	tp.HidePanel()
	if xi.pinch.window != nil {
		t.Fatalf("expected pinch cleared after HidePanel: %+v", xi.pinch)
	}

	// 3) Re-entrant Close during xiPinchBegin -> p.end() must not arm a new xi.pinch on the closed window.
	var rPinchFromPinch recorder
	var w5 *window
	w5 = &window{id: 7, p: p, h: &closeOnScrollHandler{
		recorder: &rPinchFromPinch,
		onScroll: func() {
			if len(rPinchFromPinch.scrolls) >= 2 && w5 != nil && !w5.closed {
				w5.Close()
			}
		},
	}}
	p.windows[7] = w5
	p.order = append(p.order, w5)
	xi.dispatchPinch(w5, &pinchEv)
	xi.dispatchPinch(w5, &pinchEv)
	if !w5.closed || len(rPinchFromPinch.scrolls) != 2 || rPinchFromPinch.scrolls[1].Phase != platform.ScrollEnd || xi.pinch.window != nil {
		t.Fatalf("reentrant close during pinch begin p.end() = closed:%v scrolls:%+v pinch:%+v", w5.closed, rPinchFromPinch.scrolls, xi.pinch)
	}

	// 7. EnterNotify resets valuator axes on normal crossing only (not grab/ungrab).
	xi.devices = map[int32]*xiDevice{1: {axes: []xiAxis{{number: 2, direction: xiVerticalAxis, increment: 1, value: 5, valid: true}}}}
	var enterEv xEvent
	cross := eventAs[xCrossingEvent](&enterEv)
	cross.Type = evEnterNotify
	cross.Detail = notifyNormal
	cross.Mode = notifyGrab
	w.hidden = false
	w.handle(&enterEv)
	if !xi.devices[1].axes[0].valid {
		t.Fatal("EnterNotify(NotifyGrab) must not reset valuator baseline")
	}
	cross.Mode = notifyNormal
	cross.Detail = notifyInferior
	w.handle(&enterEv)
	if !xi.devices[1].axes[0].valid {
		t.Fatal("EnterNotify(NotifyInferior) must not reset valuator baseline")
	}
	cross.Detail = notifyNormal
	w.handle(&enterEv)
	if xi.devices[1].axes[0].valid {
		t.Fatal("EnterNotify(NotifyNormal) must reset valuator baseline")
	}

	// 8. Zero platform scale clamps safely to 1.
	var r3 recorder
	wZero := &window{id: 4, p: &plat{scale: 0}, h: &r3}
	xi.scroll(wZero, &eScroll, 2, 3, false)
	if len(r3.scrolls) != 1 || r3.scrolls[0].X != 20 || r3.scrolls[0].Y != 40 {
		t.Fatalf("zero-scale scroll = %+v", r3.scrolls)
	}
}
