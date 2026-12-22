//go:build linux && !android && (amd64 || arm64)

package x11

import (
	"math"
	"math/bits"
	"runtime"
	"slices"
	"sync"
	"time"
	"unsafe"

	"github.com/ebitengine/purego"
	"github.com/linuxsong/ambi/internal/platform"
)

const (
	evGeneric          = 35
	xiAllDevices       = 0
	xiAllMasterDevices = 1
	xiButtonPress      = 4
	xiButtonRelease    = 5
	xiMotion           = 6
	xiHierarchyChanged = 11
	xiTouchBegin       = 18
	xiTouchUpdate      = 19
	xiTouchEnd         = 20
	xiTouchOwnership   = 21
	xiPointerEmulated  = 1 << 16
	xiTouchPendingEnd  = 1 << 16

	xiSlavePointer     = 3
	xiValuatorClass    = 2
	xiScrollClass      = 3
	xiTouchClass       = 8
	xiScrollVertical   = 1
	xiScrollHorizontal = 2
	xiDirectTouch      = 1
	xiDependentTouch   = 2
)

type xiAPI struct {
	queryVersion      func(uintptr, *int32, *int32) int32
	selectEvents      func(uintptr, uint64, *xiEventMask, int32) int32
	getSelectedEvents func(uintptr, uint64, *int32) *xiEventMask
	queryDevice       func(uintptr, int32, *int32) *xiDeviceInfo
	freeDeviceInfo    func(*xiDeviceInfo)
	getProperty       func(uintptr, int32, uint64, int64, int64, int32, uint64, *uint64, *int32, *uint64, *uint64, **byte) int32
	getClientPointer  func(uintptr, uint64, *int32) int32
}

var loadXInput = sync.OnceValue(func() *xiAPI {
	lib, err := purego.Dlopen("libXi.so.6", purego.RTLD_NOW|purego.RTLD_GLOBAL)
	if err != nil {
		return nil
	}
	xi := new(xiAPI)
	for _, f := range []struct {
		name string
		bind any
	}{
		{"XIQueryVersion", &xi.queryVersion},
		{"XISelectEvents", &xi.selectEvents},
		{"XIGetSelectedEvents", &xi.getSelectedEvents},
		{"XIQueryDevice", &xi.queryDevice},
		{"XIFreeDeviceInfo", &xi.freeDeviceInfo},
		{"XIGetProperty", &xi.getProperty},
		{"XIGetClientPointer", &xi.getClientPointer},
	} {
		sym, err := purego.Dlsym(lib, f.name)
		if err != nil {
			purego.Dlclose(lib)
			return nil
		}
		purego.RegisterFunc(f.bind, sym)
	}
	return xi
})

// Native LP64 layouts from Xlib.h and XInput2.h. libXi converts FP3232
// wire valuators to native doubles before handing us the cookie.
type xiCookie struct {
	xiHeader
	Cookie uint32
	Data   unsafe.Pointer
}

type xiHeader struct {
	Type      int32
	Serial    uint64
	SendEvent int32
	Display   uintptr
	Extension int32
	EventType int32
}

type xiPointer struct {
	xiHeader
	Time                   uint64
	Device, Source, Detail int32
	Root, Event, Child     uint64
	RootX, RootY, X, Y     float64
}

type xiButtonState struct {
	Length int32
	Mask   *byte
}

type xiValuatorState struct {
	xiButtonState
	Values *float64
}

type xiModifiers struct {
	Base, Latched, Locked, Effective uint32
}

type xiDeviceEvent struct {
	xiPointer
	Flags     int32
	Buttons   xiButtonState
	Valuators xiValuatorState
	Mods      xiModifiers
	Group     xiModifiers
}

type xiEventMask struct {
	Device, Length int32
	Mask           *byte
}

type xiDeviceInfo struct {
	ID                  int32
	Name                *byte
	Use, Attachment     int32
	Enabled, ClassCount int32
	Classes             **xiClass
}

type xiClass struct {
	Type, Source int32
}

type xiValuatorInfo struct {
	xiClass
	Number           int32
	Label            uint64
	Min, Max, Value  float64
	Resolution, Mode int32
}

type xiScrollInfo struct {
	xiClass
	Number, Direction int32
	Increment         float64
	Flags             int32
}

type xiTouchClassInfo struct {
	xiClass
	Mode       int32
	NumTouches int32
}

type xiTouchOwnershipEvent struct {
	xiHeader
	Time    uint64
	Device  int32
	Source  int32
	TouchID uint32
	_       uint32
	Root    uint64
	Event   uint64
	Child   uint64
	Flags   int32
	_       int32
}

const (
	xiTouchNone uint8 = iota
	xiTouchDirect
	xiTouchDependent
)

type xiPressureAxis struct {
	number int32
	min    float64
	max    float64
	valid  bool
}

type xiAxis struct {
	number    int32
	direction uint8
	increment float64
	value     float64
	valid     bool
}

type xiDevice struct {
	axes      []xiAxis
	precise   bool
	touchMode uint8
	pressure  xiPressureAxis

	// A first absolute sample establishes the baseline after entering a
	// window. A legacy button paired with that sample can supply a notch.
	seedTime   uint64
	seededAxes uint8
}

const (
	xiHorizontalAxis uint8 = 1 << iota
	xiVerticalAxis
)

type xInput struct {
	api          *xiAPI
	opcode       int32
	minor        int32
	xwayland     bool
	properties   [3]uint64
	pressureAtom uint64
	devices      map[int32]*xiDevice
	gesture      xiScrollGesture
	pinch        xiPinch
	touch        xiTouchState
}

var xiTouchpadProperties = [...]string{"libinput Tapping Enabled", "Synaptics Off", "Raw Touch Passthrough"}

func (p *plat) initXInput(api *xiAPI) {
	if api == nil {
		return
	}
	var opcode, eventBase, errorBase int32
	if p.x.queryExtension(p.dpy, "XInputExtension", &opcode, &eventBase, &errorBase) == 0 {
		return
	}
	major, minor := int32(2), int32(4)
	if api.queryVersion(p.dpy, &major, &minor) != 0 || major != 2 || minor < 1 {
		return
	}
	xi := &xInput{api: api, opcode: opcode, minor: minor}
	if !xi.selectEvents(p.dpy, p.root, xiAllDevices, xiHierarchyChanged) {
		return
	}
	xi.xwayland = p.x.queryExtension(p.dpy, "XWAYLAND", &opcode, &eventBase, &errorBase) != 0
	for i, name := range xiTouchpadProperties {
		xi.properties[i] = p.x.internAtom(p.dpy, name, 0)
	}
	xi.pressureAtom = p.x.internAtom(p.dpy, "Abs MT Pressure", 0)
	p.xi = xi
	p.refreshXInputDevices()
}

func (xi *xInput) selectWindow(dpy uintptr, window uint64, free func(unsafe.Pointer) int32) {
	events := []int{xiMotion, xiButtonPress, xiButtonRelease}
	xi.selectEvents(dpy, window, xiAllMasterDevices, events...)
	if xi.minor >= 2 {
		withTouch := []int{
			xiMotion, xiButtonPress, xiButtonRelease,
			xiTouchBegin, xiTouchUpdate, xiTouchEnd, xiTouchOwnership,
		}
		ok := xi.selectEvents(dpy, window, xiAllMasterDevices, withTouch...)
		if ok && xi.touchSelectionAccepted(dpy, window, free) {
			events = withTouch
			xi.touch.markSelected(window)
		} else if ok {
			// Restore the mouse-only mask when the server rejected touch bits
			// asynchronously so neither XI 2.2/2.3 nor a failed XI 2.4 pinch
			// selection leaves stale touch bits active.
			xi.selectEvents(dpy, window, xiAllMasterDevices, events...)
		}
	}
	if xi.minor >= 4 {
		// A rejected pinch selection must leave scroll and touch available.
		// The subsequent selection replaces the prior one on success.
		withPinch := append(slices.Clone(events), xiPinchBegin, xiPinchUpdate, xiPinchEnd)
		xi.selectEvents(dpy, window, xiAllMasterDevices, withPinch...)
	}
}

func (xi *xInput) touchSelectionAccepted(dpy uintptr, window uint64, free func(unsafe.Pointer) int32) bool {
	if xi.api != nil && xi.api.getSelectedEvents != nil {
		return xi.verifySelectedEvents(dpy, window, free, xiAllMasterDevices,
			xiTouchBegin, xiTouchUpdate, xiTouchEnd, xiTouchOwnership)
	}
	// Pure unit tests without a display connection or getSelectedEvents stub
	// trust selectEvents directly.
	return dpy == 0
}

func (xi *xInput) verifySelectedEvents(dpy uintptr, window uint64, free func(unsafe.Pointer) int32, device int32, events ...int) bool {
	var count int32
	selected := xi.api.getSelectedEvents(dpy, window, &count)
	if selected == nil {
		return false
	}
	if free != nil {
		defer free(unsafe.Pointer(selected))
	}
	if count <= 0 {
		return false
	}
	for _, selection := range unsafe.Slice(selected, count) {
		if selection.Device != device || selection.Mask == nil || selection.Length <= 0 {
			continue
		}
		mask := unsafe.Slice(selection.Mask, selection.Length)
		if xiMaskHasAll(mask, events) {
			return true
		}
	}
	return false
}

func xiMaskHasAll(mask []byte, events []int) bool {
	for _, event := range events {
		if event < 0 || event/8 >= len(mask) || mask[event/8]&(1<<(event%8)) == 0 {
			return false
		}
	}
	return true
}

func (xi *xInput) selectEvents(dpy uintptr, window uint64, device int32, events ...int) bool {
	var mask [4]byte
	valid := false
	for _, event := range events {
		if event < 0 || event/8 >= len(mask) {
			continue
		}
		mask[event/8] |= 1 << (event % 8)
		valid = true
	}
	if !valid {
		return false
	}
	selection := xiEventMask{Device: device, Length: int32(len(mask)), Mask: &mask[0]}
	ok := xi.api.selectEvents(dpy, window, &selection, 1) == 0
	runtime.KeepAlive(&mask)
	runtime.KeepAlive(&selection)
	return ok
}

func (p *plat) refreshXInputDevices() {
	xi := p.xi
	var count int32
	list := xi.api.queryDevice(p.dpy, xiAllDevices, &count)
	if list == nil {
		return
	}
	defer xi.api.freeDeviceInfo(list)
	if count <= 0 {
		return
	}
	devices := make(map[int32]*xiDevice)
	for _, info := range unsafe.Slice(list, count) {
		if info.Use != xiSlavePointer || info.Enabled == 0 {
			continue
		}
		d := &xiDevice{}
		var classes []*xiClass
		if info.Classes != nil && info.ClassCount > 0 {
			classes = unsafe.Slice(info.Classes, info.ClassCount)
		}
		xi.parseDeviceClasses(d, classes)
		if !xi.xwayland && !xiXWaylandDevice(info.Name) {
			for _, atom := range xi.properties {
				if p.xiBoolProperty(info.ID, atom) {
					d.precise = true
					break
				}
			}
		}
		devices[info.ID] = d
	}
	xi.devices = devices
}

func (xi *xInput) parseDeviceClasses(d *xiDevice, classes []*xiClass) {
	for _, class := range classes {
		if class == nil {
			continue
		}
		switch class.Type {
		case xiScrollClass:
			scroll := (*xiScrollInfo)(unsafe.Pointer(class))
			if axis := xiLoadAxis(scroll, classes); axis.increment != 0 {
				d.axes = append(d.axes, axis)
			}
		case xiTouchClass:
			tc := (*xiTouchClassInfo)(unsafe.Pointer(class))
			switch tc.Mode {
			case xiDirectTouch:
				d.touchMode = xiTouchDirect
			case xiDependentTouch:
				d.touchMode = xiTouchDependent
			}
		case xiValuatorClass:
			if xi.pressureAtom == 0 {
				continue
			}
			v := (*xiValuatorInfo)(unsafe.Pointer(class))
			span := v.Max - v.Min
			if v.Label == xi.pressureAtom && v.Number >= 0 && isFinite(v.Min) && isFinite(v.Max) && isFinite(span) && span > 0 {
				d.pressure = xiPressureAxis{number: v.Number, min: v.Min, max: v.Max, valid: true}
			}
		}
	}
}

func (xi *xInput) acceptsDirectTouch(source int32) bool {
	d := xi.devices[source]
	return d == nil || d.touchMode != xiTouchDependent
}

func (xi *xInput) isDirectTouchEmulationSource(source int32) bool {
	d := xi.devices[source]
	return (d != nil && d.touchMode == xiTouchDirect) || xi.touch.hasActiveSource(source)
}

func (xi *xInput) shouldSuppressEmulatedPointer(w *window, e *xiDeviceEvent) bool {
	return w != nil && xi.touch.isSelected(w.id) && e.Flags&xiPointerEmulated != 0 && xi.isDirectTouchEmulationSource(e.Source)
}

func xiXWaylandDevice(name *byte) bool {
	const prefix = "xwayland-"
	if name == nil {
		return false
	}
	for i := range len(prefix) {
		b := *(*byte)(unsafe.Add(unsafe.Pointer(name), i))
		if b == 0 || b != prefix[i] {
			return false
		}
	}
	return true
}

func isFinite(v float64) bool {
	return !math.IsNaN(v) && !math.IsInf(v, 0)
}

func isFiniteNonZero(v float64) bool {
	return v != 0 && isFinite(v)
}

func xiLoadAxis(scroll *xiScrollInfo, classes []*xiClass) xiAxis {
	if scroll == nil || scroll.Number < 0 || !isFiniteNonZero(scroll.Increment) {
		return xiAxis{}
	}
	axis := xiAxis{number: scroll.Number, increment: scroll.Increment}
	switch scroll.Direction {
	case xiScrollHorizontal:
		axis.direction = xiHorizontalAxis
	case xiScrollVertical:
		axis.direction = xiVerticalAxis
	default:
		return xiAxis{}
	}
	for _, class := range classes {
		if class != nil && class.Type == xiValuatorClass {
			v := (*xiValuatorInfo)(unsafe.Pointer(class))
			if v.Number == axis.number {
				if isFinite(v.Value) {
					axis.value, axis.valid = v.Value, true
				}
				break
			}
		}
	}
	return axis
}

func (p *plat) xiBoolProperty(device int32, atom uint64) bool {
	if atom == 0 {
		return false
	}
	const xaInteger = 19
	var typ, count, after uint64
	var format int32
	var data *byte
	status := p.xi.api.getProperty(p.dpy, device, atom, 0, 1, 0, xaInteger, &typ, &format, &count, &after, &data)
	if data != nil && p.x != nil {
		p.x.free(unsafe.Pointer(data))
	}
	return status == 0 && typ == xaInteger && format == 8 && count == 1 && after == 0
}

func (p *plat) dispatchXInput(ev *xEvent) {
	xi := p.xi
	cookie := eventAs[xiCookie](ev)
	if xi == nil || cookie.Extension != xi.opcode || p.x.getEventData(p.dpy, cookie) == 0 {
		return
	}
	defer p.x.freeEventData(p.dpy, cookie)
	switch cookie.EventType {
	case xiHierarchyChanged:
		xi.gesture.end()
		if p.ffiTripped() || p.xi == nil {
			return
		}
		xi.pinch.end()
		if p.ffiTripped() || p.xi == nil {
			return
		}
		p.refreshXInputDevices()
		if p.ffiTripped() || p.xi == nil {
			return
		}
		p.xi.cancelRemovedDeviceTouches(p)
	case xiMotion, xiButtonPress, xiButtonRelease:
		if cookie.Data == nil {
			return
		}
		event := (*xiDeviceEvent)(cookie.Data)
		if w := p.windows[event.Event]; w != nil {
			xi.pointer(w, event)
		}
	case xiTouchBegin, xiTouchUpdate, xiTouchEnd:
		if cookie.Data == nil {
			return
		}
		event := (*xiDeviceEvent)(cookie.Data)
		if w := p.windows[event.Event]; w != nil {
			xi.dispatchTouch(w, event)
		}
	case xiTouchOwnership:
		if cookie.Data == nil {
			return
		}
		event := (*xiTouchOwnershipEvent)(cookie.Data)
		if w := p.windows[event.Event]; w != nil {
			xi.dispatchTouchOwnership(w, event)
		}
	case xiPinchBegin, xiPinchUpdate, xiPinchEnd:
		if cookie.Data == nil {
			return
		}
		event := (*xiPinchEvent)(cookie.Data)
		if w := p.windows[event.Event]; w != nil {
			xi.dispatchPinch(w, event)
		}
	}
}

func (xi *xInput) pointer(w *window, e *xiDeviceEvent) {
	device := xi.devices[e.Source]
	if e.EventType == xiMotion {
		if device != nil {
			dx, dy, seed := device.scroll(e.Valuators)
			if e.Time != device.seedTime {
				device.seedTime, device.seededAxes = e.Time, 0
			}
			device.seededAxes |= seed
			if dx != 0 {
				device.seededAxes &^= xiHorizontalAxis
			}
			if dy != 0 {
				device.seededAxes &^= xiVerticalAxis
			}
			if dx != 0 || dy != 0 {
				xi.scroll(w, e, dx, dy, device.precise)
				return
			}
		}
		if xi.shouldSuppressEmulatedPointer(w, e) {
			return
		}
		w.pointerMove(int32(math.Floor(e.X)), int32(math.Floor(e.Y)), e.Mods.Effective, inputTime(e.Time))
		return
	}

	button := uint32(e.Detail)
	if dx, dy, ok := scrollDelta(button); ok {
		if e.EventType == xiButtonPress && device.useWheelButton(e, dx != 0) {
			xi.scroll(w, e, dx, dy, device != nil && device.precise)
		}
		return
	}
	if xi.shouldSuppressEmulatedPointer(w, e) {
		return
	}
	eventType := int32(evButtonRelease)
	if e.EventType == xiButtonPress {
		eventType = evButtonPress
	}
	w.button(&xButtonEvent{
		xAnyEvent: xAnyEvent{Type: eventType, Window: e.Event},
		Time:      e.Time, X: int32(math.Floor(e.X)), Y: int32(math.Floor(e.Y)),
		XRoot: int32(math.Floor(e.RootX)), YRoot: int32(math.Floor(e.RootY)),
		State: e.Mods.Effective, Button: button,
	})
}

// Legacy wheel buttons created from a scroll valuator are marked emulated.
// A motion created from a real wheel button can also carry this flag; the
// motion is authoritative except when it only seeded a baseline.
func (d *xiDevice) useWheelButton(e *xiDeviceEvent, horizontal bool) bool {
	if e.Flags&xiPointerEmulated == 0 {
		return true
	}
	axis := xiVerticalAxis
	if horizontal {
		axis = xiHorizontalAxis
	}
	if d != nil && d.seedTime == e.Time && d.seededAxes&axis != 0 {
		d.seededAxes &^= axis
		return true
	}
	return false
}

// xiMaxScrollSteps bounds a single XI2 valuator jump so driver resets or
// missed crossing transitions re-seed the baseline instead of leaping.
const xiMaxScrollSteps = 256

func decodeXIValuators(v xiValuatorState) ([]byte, []float64, bool) {
	if v.Length <= 0 || v.Mask == nil || v.Values == nil {
		return nil, nil, false
	}
	mask := unsafe.Slice(v.Mask, v.Length)
	count := 0
	for _, b := range mask {
		count += bits.OnesCount8(b)
	}
	return mask, unsafe.Slice(v.Values, count), true
}

// xiValuatorSample looks up valuator number in mask and values and returns the
// raw value without filtering non-finite samples so callers decide whether to
// invalidate state or ignore the sample.
func xiValuatorSample(mask []byte, values []float64, number int32) (float64, bool) {
	if number < 0 {
		return 0, false
	}
	index, bit := int(number)/8, byte(1<<(uint32(number)%8))
	if index >= len(mask) || mask[index]&bit == 0 {
		return 0, false
	}
	offset := bits.OnesCount8(mask[index] & (bit - 1))
	for _, b := range mask[:index] {
		offset += bits.OnesCount8(b)
	}
	if offset >= len(values) {
		return 0, false
	}
	return values[offset], true
}

func (d *xiDevice) scroll(v xiValuatorState) (x, y float32, seededAxes uint8) {
	if len(d.axes) == 0 {
		return 0, 0, 0
	}
	mask, values, ok := decodeXIValuators(v)
	if !ok {
		return 0, 0, 0
	}
	for i := range d.axes {
		axis := &d.axes[i]
		delta, seeded := axis.delta(mask, values)
		if axis.direction == xiHorizontalAxis {
			x += delta
		} else {
			y += delta
		}
		if seeded {
			seededAxes |= axis.direction
		}
	}
	if x != 0 {
		seededAxes &^= xiHorizontalAxis
	}
	if y != 0 {
		seededAxes &^= xiVerticalAxis
	}
	return x, y, seededAxes
}

func (a *xiAxis) delta(mask []byte, values []float64) (delta float32, seeded bool) {
	if !isFiniteNonZero(a.increment) {
		return 0, false
	}
	value, ok := xiValuatorSample(mask, values, a.number)
	if !ok {
		return 0, false
	}
	if !isFinite(value) {
		a.valid = false
		return 0, false
	}
	if !a.valid {
		a.value, a.valid = value, true
		return 0, true
	}
	steps := (value - a.value) / a.increment
	if !isFinite(steps) || math.Abs(steps) > xiMaxScrollSteps {
		a.value, a.valid = value, true
		return 0, true
	}
	a.value = value
	return float32(steps * scrollLine), false
}

func (xi *xInput) endWindowGestures(w *window) {
	if xi.gesture.window == w {
		xi.gesture.end()
	}
	if xi.pinch.window == w {
		xi.pinch.end()
	}
	xi.cancelWindowTouches(w)
}

func (xi *xInput) resetAxes() {
	for _, d := range xi.devices {
		d.seededAxes = 0
		for i := range d.axes {
			d.axes[i].valid = false
		}
	}
}

// XI2 smooth scrolling has no finger-up event. Keep D167's routing for
// recognized touchpads by grouping their samples across short pauses.
const xiScrollIdle = 150 * time.Millisecond

type xiScrollGesture struct {
	window   *window
	source   int32
	time     uint32
	event    platform.ScrollEvent
	deadline time.Time
}

func (xi *xInput) scroll(w *window, e *xiDeviceEvent, dx, dy float32, precise bool) {
	if w.closed || w.hidden {
		xi.endWindowGestures(w)
		return
	}
	g := &xi.gesture
	when := uint32(e.Time)
	if !precise || g.window != w || g.source != e.Source || when-g.time >= uint32(xiScrollIdle/time.Millisecond) {
		g.end()
		if w.closed || w.hidden {
			xi.endWindowGestures(w)
			return
		}
	}
	scale := w.p.scale
	if scale <= 0 {
		scale = 1
	}
	ev := platform.ScrollEvent{
		X: float32(e.X) / scale, Y: float32(e.Y) / scale,
		DX: dx, DY: dy, Precise: precise, Mods: modifiersFromState(e.Mods.Effective),
		Time: inputTime(e.Time),
	}
	if precise {
		ev.Phase = platform.ScrollUpdate
		if g.window == nil {
			ev.Phase = platform.ScrollBegin
		}
		*g = xiScrollGesture{window: w, source: e.Source, time: when, event: ev, deadline: time.Now().Add(xiScrollIdle)}
	}
	w.h.Scroll(ev)
}

func (g *xiScrollGesture) end() {
	w, ev := g.window, g.event
	*g = xiScrollGesture{}
	if w != nil && !w.closed {
		// Synthesized after an idle gap or another gesture: no input time.
		ev.Phase, ev.DX, ev.DY, ev.Time = platform.ScrollEnd, 0, 0, time.Time{}
		w.h.Scroll(ev)
	}
}
