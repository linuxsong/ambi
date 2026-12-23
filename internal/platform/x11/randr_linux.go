//go:build linux && !android && (amd64 || arm64)

package x11

import (
	"slices"
	"sync"
	"time"
	"unsafe"

	"github.com/ebitengine/purego"
	"github.com/linuxsong/ambi/internal/platform"
)

// RandR is optional: it only tells each window its display's refresh rate
// (ADR-021 2.3, D1083). Without libXrandr.so.2 or RandR 1.3, windows are
// paced at defaultFrameInterval.

// RandR event codes (relative to the extension's event base) and masks.
const (
	rrScreenChangeNotify     = 0
	rrNotify                 = 1
	rrScreenChangeNotifyMask = 1 << 0
	rrCrtcChangeNotifyMask   = 1 << 1
	rrOutputChangeNotifyMask = 1 << 2
)

// Mirrors of the Xrandr.h structs (LP64 layout, checked by
// TestRandRLayout).
type xrrModeInfo struct {
	id                           uint64
	width, height                uint32
	dotClock                     uint64
	hSyncStart, hSyncEnd, hTotal uint32
	hSkew, vSyncStart, vSyncEnd  uint32
	vTotal                       uint32
	name                         *byte
	nameLength                   uint32
	modeFlags                    uint64
}

type xrrScreenResources struct {
	timestamp, configTimestamp uint64
	ncrtc                      int32
	crtcs                      *uint64
	noutput                    int32
	outputs                    *uint64
	nmode                      int32
	modes                      *xrrModeInfo
}

type xrrCrtcInfo struct {
	timestamp     uint64
	x, y          int32
	width, height uint32
	mode          uint64
	rotation      uint16
	noutput       int32
	outputs       *uint64
	rotations     uint16
	npossible     int32
	possible      *uint64
}

type xrrOutputInfo struct {
	timestamp     uint64
	crtc          uint64
	name          *byte
	nameLen       int32
	mmWidth       uint64
	mmHeight      uint64
	connection    uint16
	subpixelOrder uint16
	ncrtc         int32
	crtcs         *uint64
	nclone        int32
	clones        *uint64
	nmode         int32
	npreferred    int32
	modes         *uint64
}

// xrrMonitorInfo mirrors XRRMonitorInfo (Xrandr.h LP64 layout).
type xrrMonitorInfo struct {
	name      uint64
	primary   int32
	automatic int32
	noutput   int32
	x, y      int32
	width     int32
	height    int32
	mwidth    int32
	mheight   int32
	outputs   *uint64
}

// randrAPI holds the libXrandr functions, bound once per process.
type randrAPI struct {
	queryExtension            func(dpy uintptr, eventBase, errorBase *int32) int32
	queryVersion              func(dpy uintptr, major, minor *int32) int32
	selectInput               func(dpy uintptr, w uint64, mask int32)
	getScreenResourcesCurrent func(dpy uintptr, w uint64) *xrrScreenResources
	freeScreenResources       func(res *xrrScreenResources)
	getCrtcInfo               func(dpy uintptr, res *xrrScreenResources, crtc uint64) *xrrCrtcInfo
	freeCrtcInfo              func(info *xrrCrtcInfo)
	getOutputInfo             func(dpy uintptr, res *xrrScreenResources, output uint64) *xrrOutputInfo
	freeOutputInfo            func(info *xrrOutputInfo)
	getOutputPrimary          func(dpy uintptr, w uint64) uint64
	getMonitors               func(dpy uintptr, w uint64, getActive int32, nmonitors *int32) *xrrMonitorInfo
	freeMonitors              func(monitors *xrrMonitorInfo)
	updateConfiguration       func(ev *xEvent) int32
}

var (
	randrOnce sync.Once
	randrLib  *randrAPI
)

func loadRandR() *randrAPI {
	randrOnce.Do(func() { randrLib = bindRandR() })
	return randrLib
}

func bindRandR() *randrAPI {
	lib, err := purego.Dlopen("libXrandr.so.2", purego.RTLD_NOW|purego.RTLD_GLOBAL)
	if err != nil {
		return nil
	}
	r := new(randrAPI)
	for _, f := range []struct {
		name string
		fn   any
	}{
		{"XRRQueryExtension", &r.queryExtension},
		{"XRRQueryVersion", &r.queryVersion},
		{"XRRSelectInput", &r.selectInput},
		{"XRRGetScreenResourcesCurrent", &r.getScreenResourcesCurrent},
		{"XRRFreeScreenResources", &r.freeScreenResources},
		{"XRRGetCrtcInfo", &r.getCrtcInfo},
		{"XRRFreeCrtcInfo", &r.freeCrtcInfo},
		{"XRRUpdateConfiguration", &r.updateConfiguration},
	} {
		sym, err := purego.Dlsym(lib, f.name)
		if err != nil {
			return nil
		}
		purego.RegisterFunc(f.fn, sym)
	}
	if getSym, err := purego.Dlsym(lib, "XRRGetOutputInfo"); err == nil {
		if freeSym, err := purego.Dlsym(lib, "XRRFreeOutputInfo"); err == nil {
			purego.RegisterFunc(&r.getOutputInfo, getSym)
			purego.RegisterFunc(&r.freeOutputInfo, freeSym)
		}
	}
	if sym, err := purego.Dlsym(lib, "XRRGetOutputPrimary"); err == nil {
		purego.RegisterFunc(&r.getOutputPrimary, sym)
	}
	if getSym, err := purego.Dlsym(lib, "XRRGetMonitors"); err == nil {
		if freeSym, err := purego.Dlsym(lib, "XRRFreeMonitors"); err == nil {
			purego.RegisterFunc(&r.getMonitors, getSym)
			purego.RegisterFunc(&r.freeMonitors, freeSym)
		}
	}
	return r
}

// initRandR enables refresh rate queries when the server has RandR 1.3 and
// asks for the root window events that change CRTCs.
func (p *plat) initRandR() {
	r := loadRandR()
	if r == nil {
		return
	}
	var eventBase, errorBase, major, minor int32
	if r.queryExtension(p.dpy, &eventBase, &errorBase) == 0 || r.queryVersion(p.dpy, &major, &minor) == 0 ||
		major < 1 || major == 1 && minor < 3 {
		return
	}
	r.selectInput(p.dpy, p.root, rrScreenChangeNotifyMask|rrCrtcChangeNotifyMask|rrOutputChangeNotifyMask)
	p.rr, p.rrEventBase = r, eventBase
	p.rrMajor, p.rrMinor = major, minor
}

// randrEvent handles RandR events on the root window: the CRTCs may have
// changed, so every window's refresh rate is queried again.
func (p *plat) randrEvent(ev *xEvent) bool {
	if p.rr == nil {
		return false
	}
	if t := ev.any().Type; t != p.rrEventBase+rrScreenChangeNotify && t != p.rrEventBase+rrNotify {
		return false
	}
	p.rr.updateConfiguration(ev)
	p.crtcsValid = false
	p.displaysDirty = true
	platform.NoteExternalEvent(platform.ExternalEventSystemPref)
	for _, w := range p.order {
		w.rateStale = true
	}
	return true
}

// frameIntervalOf returns w's frame interval from the refresh rate of the
// CRTC it overlaps most.
func (p *plat) frameIntervalOf(w *window) time.Duration {
	if p.rr == nil {
		return defaultFrameInterval
	}
	if !p.crtcsValid {
		p.crtcs, p.crtcsValid = p.rr.crtcRates(p.dpy, p.root), true
	}
	var x, y int32
	var child uint64
	if len(p.crtcs) == 0 || p.x.translateCoordinates(p.dpy, w.id, p.root, 0, 0, &x, &y, &child) == 0 {
		return defaultFrameInterval
	}
	return frameIntervalFor(p.crtcs, x, y, w.currentSize.w, w.currentSize.h)
}

// crtcRates lists the active CRTCs and the refresh rates of their modes.
func (r *randrAPI) crtcRates(dpy uintptr, root uint64) []crtcRate {
	res := r.getScreenResourcesCurrent(dpy, root)
	if res == nil {
		return nil
	}
	defer r.freeScreenResources(res)
	var modes []xrrModeInfo
	if res.modes != nil && res.nmode > 0 {
		modes = unsafe.Slice(res.modes, res.nmode)
	}
	var ids []uint64
	if res.crtcs != nil && res.ncrtc > 0 {
		ids = unsafe.Slice(res.crtcs, res.ncrtc)
	}
	var primaryOut uint64
	if r.getOutputPrimary != nil {
		primaryOut = r.getOutputPrimary(dpy, root)
	}
	var out []crtcRate
	for _, id := range ids {
		if rate, ok := r.activeCrtcRate(dpy, res, id, modes, primaryOut); ok {
			out = append(out, rate)
		}
	}
	return out
}

func (r *randrAPI) activeCrtcRate(dpy uintptr, res *xrrScreenResources, id uint64, modes []xrrModeInfo, primaryOut uint64) (crtcRate, bool) {
	c := r.getCrtcInfo(dpy, res, id)
	if c == nil {
		return crtcRate{}, false
	}
	defer r.freeCrtcInfo(c)
	if c.mode == 0 || c.width == 0 || c.height == 0 {
		return crtcRate{}, false
	}
	primary, _, name, outID := r.crtcOutputMeta(dpy, res, c, primaryOut, id)
	return crtcRate{
		x:          c.x,
		y:          c.y,
		width:      c.width,
		height:     c.height,
		hz:         modeRefreshForID(modes, c.mode),
		primary:    primary,
		outputName: name,
		outputID:   outID,
		crtcID:     id,
	}, true
}

func modeRefreshForID(modes []xrrModeInfo, modeID uint64) float64 {
	for i := range modes {
		if m := &modes[i]; m.id == modeID {
			return modeRefresh(m.dotClock, m.hTotal, m.vTotal, m.modeFlags)
		}
	}
	return 0
}

func (r *randrAPI) crtcOutputMeta(dpy uintptr, res *xrrScreenResources, c *xrrCrtcInfo, primaryOut, crtcID uint64) (bool, string, string, uint64) {
	if c.outputs == nil || c.noutput <= 0 {
		primary, id, name, outID := x11CanonicalCRTCOutput(nil, crtcID)
		return primary, id, name, outID
	}
	outIDs := unsafe.Slice(c.outputs, c.noutput)
	refs := make([]x11OutputRef, 0, len(outIDs))
	for _, outID := range outIDs {
		refs = append(refs, x11OutputRef{
			id:      outID,
			name:    r.outputName(dpy, res, outID),
			primary: primaryOut != 0 && outID == primaryOut,
		})
	}
	return x11CanonicalCRTCOutput(refs, crtcID)
}

func (r *randrAPI) outputName(dpy uintptr, res *xrrScreenResources, outID uint64) string {
	if r.getOutputInfo == nil || r.freeOutputInfo == nil {
		return ""
	}
	oi := r.getOutputInfo(dpy, res, outID)
	if oi == nil {
		return ""
	}
	defer r.freeOutputInfo(oi)
	if oi.name == nil || oi.nameLen <= 0 {
		return ""
	}
	return string(unsafe.Slice(oi.name, oi.nameLen))
}

func (p *plat) queryDisplays() []x11Display {
	if !p.supportsEWMHState() {
		return nil
	}
	work := p.trayNetWorkArea()
	if work == nil || work.empty() {
		return nil
	}
	if p.rr != nil && !p.crtcsValid {
		p.crtcs, p.crtcsValid = p.rr.crtcRates(p.dpy, p.root), true
	}
	return x11BuildDisplays(p.crtcs, work)
}

func (p *plat) ensureRootPropertyMask() {
	if p.x == nil || p.dpy == 0 || p.root == 0 || p.x.selectInput == nil {
		return
	}
	mask := int64(maskPropertyChange)
	if p.x.getWindowAttributes != nil {
		var attrs xWindowAttributes
		if p.x.getWindowAttributes(p.dpy, p.root, &attrs) != 0 {
			mask |= attrs.YourEventMask
		}
	}
	p.x.selectInput(p.dpy, p.root, mask)
}

func (p *plat) rootPropertyEvent(pe *xPropertyEvent) bool {
	if pe == nil || pe.Window != p.root {
		return false
	}
	if pe.Atom != p.atoms.netWorkarea && pe.Atom != p.atoms.netCurrentDesktop {
		return false
	}
	p.displaysDirty = true
	platform.NoteExternalEvent(platform.ExternalEventSystemPref)
	return true
}

func (p *plat) randrMonitors() []x11Monitor {
	if p.rr == nil {
		return nil
	}
	if !p.crtcsValid {
		p.crtcs, p.crtcsValid = p.rr.crtcRates(p.dpy, p.root), true
	}
	if mons := p.queryRandR15Monitors(); len(mons) > 0 {
		return mons
	}
	return x11MonitorsFromCRTCs(p.crtcs)
}

func (p *plat) queryRandR15Monitors() []x11Monitor {
	if p.rr == nil || !x11RandR15VersionSupported(p.rrMajor, p.rrMinor) || p.rr.getMonitors == nil || p.rr.freeMonitors == nil {
		return nil
	}
	var count int32
	list := p.rr.getMonitors(p.dpy, p.root, 1, &count)
	if list == nil || count <= 0 {
		if list != nil {
			p.rr.freeMonitors(list)
		}
		return nil
	}
	defer p.rr.freeMonitors(list)
	items := unsafe.Slice(list, count)
	out := make([]x11Monitor, 0, len(items))
	var res *xrrScreenResources
	var primaryOut uint64
	resLoaded := false
	defer func() {
		if res != nil {
			p.rr.freeScreenResources(res)
		}
	}()
	for _, m := range items {
		if m.width <= 0 || m.height <= 0 {
			continue
		}
		bounds := x11Rect{x: m.x, y: m.y, width: m.width, height: m.height}
		atomName := p.atomName(m.name)
		var refs []x11OutputRef
		if atomName == "" && m.outputs != nil && m.noutput > 0 {
			if !resLoaded {
				resLoaded = true
				res = p.rr.getScreenResourcesCurrent(p.dpy, p.root)
				if p.rr.getOutputPrimary != nil {
					primaryOut = p.rr.getOutputPrimary(p.dpy, p.root)
				}
			}
			refs = p.randr15OutputRefs(res, primaryOut, unsafe.Slice(m.outputs, m.noutput))
		}
		id, name := x11ResolveRandR15MonitorID(atomName, refs, p.crtcs, bounds)
		if id == "" {
			continue
		}
		out = append(out, x11Monitor{
			id:      id,
			name:    name,
			primary: m.primary != 0,
			bounds:  bounds,
			hz:      matchCRTCRefreshHz(p.crtcs, bounds, id),
		})
	}
	return out
}

func (p *plat) randr15OutputRefs(res *xrrScreenResources, primaryOut uint64, outIDs []uint64) []x11OutputRef {
	refs := make([]x11OutputRef, 0, len(outIDs))
	for _, outID := range outIDs {
		if outID == 0 {
			continue
		}
		var name string
		primary := primaryOut != 0 && outID == primaryOut
		for _, c := range p.crtcs {
			if c.outputID == outID {
				name = c.outputName
				if c.primary {
					primary = true
				}
				break
			}
		}
		if name == "" && res != nil {
			name = p.rr.outputName(p.dpy, res, outID)
		}
		refs = append(refs, x11OutputRef{id: outID, name: name, primary: primary})
	}
	return refs
}

func matchCRTCRefreshHz(crtcs []crtcRate, bounds x11Rect, id string) float32 {
	for _, c := range crtcs {
		if c.hz < minRefreshRate || c.hz > maxRefreshRate {
			continue
		}
		if c.outputName == id || (c.x == bounds.x && c.y == bounds.y && int32(c.width) == bounds.width && int32(c.height) == bounds.height) {
			return float32(c.hz)
		}
	}
	return 0
}

// Displays implements platform.DisplayManager with logical projection separated
// from physical placement clamping.
func (p *plat) Displays() []platform.DisplayInfo {
	if p == nil {
		return nil
	}
	var work *x11Rect
	if p.supportsEWMHState() {
		work = p.trayNetWorkArea()
	}
	return x11LogicalDisplays(p.randrMonitors(), work, p.scale)
}

// WatchDisplays implements platform.DisplayManager. Passing nil stops notifying
// and is idempotent.
func (p *plat) WatchDisplays(changed func()) {
	if p == nil {
		return
	}
	p.watchDisplays = changed
	if changed == nil {
		p.displaysDirty = false
		return
	}
	p.ensureRootPropertyMask()
}

func (w *window) isLiveRegularWindow() bool {
	return w != nil && !w.closed && w.panel == nil
}

func (p *plat) flushDisplayChanges() {
	if p == nil || !p.displaysDirty || p.isShuttingDown() {
		return
	}
	p.displaysDirty = false
	displays := p.Displays()
	hasWatcher := p.watchDisplays != nil
	for _, w := range slices.Clone(p.order) {
		if !w.isLiveRegularWindow() {
			continue
		}
		w.refreshDisplayOwnership(displays, !hasWatcher)
	}
	if hasWatcher {
		p.watchDisplays()
	}
}

// DisplayID implements platform.WindowDisplay.
func (w *window) DisplayID() string {
	if !w.isLiveRegularWindow() {
		return ""
	}
	return w.lastDisplayID
}

func (w *window) resolveDisplayID(displays []platform.DisplayInfo) string {
	if !w.isLiveRegularWindow() || len(displays) == 0 {
		return ""
	}
	if w.hidden || w.observed.wmHidden || w.observed.icccmIconic || !w.isMapped() {
		return x11KeepOrClearHiddenDisplay(w.lastDisplayID, displays)
	}
	var rx, ry int32
	var child uint64
	if w.p.x.translateCoordinates(w.p.dpy, w.id, w.p.root, 0, 0, &rx, &ry, &child) == 0 {
		return x11KeepOrClearHiddenDisplay(w.lastDisplayID, displays)
	}
	s := w.p.scale
	if s <= 0 {
		s = 1
	}
	rect := platform.Rect{
		X: float32(rx) / s,
		Y: float32(ry) / s,
		W: float32(w.currentSize.w) / s,
		H: float32(w.currentSize.h) / s,
	}
	if idx := platform.PickDisplayForRect(rect, displays, false); idx >= 0 {
		return displays[idx].ID
	}
	return ""
}

func (w *window) refreshDisplayOwnership(displays []platform.DisplayInfo, notify bool) {
	if !w.isLiveRegularWindow() {
		return
	}
	nextID := w.resolveDisplayID(displays)
	if nextID == w.lastDisplayID {
		return
	}
	w.lastDisplayID = nextID
	if !notify {
		return
	}
	if dh, ok := w.h.(platform.DisplayHandler); ok {
		dh.DisplayChanged(nextID)
	}
}
