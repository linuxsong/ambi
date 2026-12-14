//go:build linux && !android && (amd64 || arm64)

package x11

import (
	"sync"

	"github.com/ebitengine/purego"
)

const (
	xFixesSelectionNotify            = 0
	xFixesSetSelectionOwnerMask      = 1 << 0
	xFixesSelectionWindowDestroyMask = 1 << 1
	xFixesSelectionClientCloseMask   = 1 << 2
	xFixesSelectionNotifyMask        = xFixesSetSelectionOwnerMask | xFixesSelectionWindowDestroyMask | xFixesSelectionClientCloseMask
)

// xFixesSelectionNotifyEvent mirrors XFixesSelectionNotifyEvent on Linux LP64.
type xFixesSelectionNotifyEvent struct {
	xAnyEvent
	Subtype            int32
	_                  int32
	Owner              uint64
	Selection          uint64
	Timestamp          uint64
	SelectionTimestamp uint64
}

type xFixesAPI struct {
	queryExtension       func(dpy uintptr, eventBase, errorBase *int32) int32
	queryVersion         func(dpy uintptr, major, minor *int32) int32
	selectSelectionInput func(dpy uintptr, win, selection, eventMask uint64)
}

var (
	xfixesOnce sync.Once
	xfixesLib  *xFixesAPI
)

func loadXFixes() *xFixesAPI {
	xfixesOnce.Do(func() { xfixesLib = bindXFixes() })
	return xfixesLib
}

func bindXFixes() *xFixesAPI {
	lib, err := purego.Dlopen("libXfixes.so.3", purego.RTLD_NOW|purego.RTLD_GLOBAL)
	if err != nil {
		return nil
	}
	f := new(xFixesAPI)
	for _, symSpec := range []struct {
		name string
		fn   any
	}{
		{"XFixesQueryExtension", &f.queryExtension},
		{"XFixesQueryVersion", &f.queryVersion},
		{"XFixesSelectSelectionInput", &f.selectSelectionInput},
	} {
		sym, err := purego.Dlsym(lib, symSpec.name)
		if err != nil {
			return nil
		}
		purego.RegisterFunc(symSpec.fn, sym)
	}
	return f
}

// initXFixes subscribes to XFixes selection-owner change notifications on
// _NET_WM_CM_S<screen> when available so compositor release without window
// destruction wakes all windows immediately.
func (p *plat) initXFixes() {
	if p == nil || p.dpy == 0 || p.root == 0 || p.atoms.netWMCMSelection == 0 {
		return
	}
	f := loadXFixes()
	if f == nil {
		return
	}
	var eventBase, errorBase, major, minor int32
	if f.queryExtension(p.dpy, &eventBase, &errorBase) == 0 || f.queryVersion(p.dpy, &major, &minor) == 0 || major < 1 {
		return
	}
	f.selectSelectionInput(p.dpy, p.root, p.atoms.netWMCMSelection, xFixesSelectionNotifyMask)
	p.xfixes, p.xfixesEventBase = f, eventBase
}

func (p *plat) xfixesEvent(ev *xEvent) bool {
	if p.xfixes == nil || ev.any().Type != p.xfixesEventBase+xFixesSelectionNotify {
		return false
	}
	e := eventAs[xFixesSelectionNotifyEvent](ev)
	if e.Selection == p.atoms.netWMCMSelection {
		p.refreshCompositor()
	}
	return true
}
