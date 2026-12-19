//go:build linux && !android && (amd64 || arm64)

package x11

import (
	"sync"
	"time"
	"unsafe"

	"github.com/ebitengine/purego"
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
	primary, name := r.crtcOutputMeta(dpy, res, c, primaryOut)
	return crtcRate{
		x:          c.x,
		y:          c.y,
		width:      c.width,
		height:     c.height,
		hz:         modeRefreshForID(modes, c.mode),
		primary:    primary,
		outputName: name,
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

func (r *randrAPI) crtcOutputMeta(dpy uintptr, res *xrrScreenResources, c *xrrCrtcInfo, primaryOut uint64) (bool, string) {
	if c.outputs == nil || c.noutput <= 0 {
		return false, ""
	}
	var primary bool
	var name string
	for _, outID := range unsafe.Slice(c.outputs, c.noutput) {
		if primaryOut != 0 && outID == primaryOut {
			primary = true
		}
		if name == "" {
			name = r.outputName(dpy, res, outID)
		}
	}
	return primary, name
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
