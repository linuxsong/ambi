//go:build linux && !android

package main

import (
	"fmt"
	"math"
	"os"
	"strings"
	"sync"
	"unsafe"

	"github.com/ebitengine/purego"
)

var (
	x11Once            sync.Once
	x11InitErr         error
	xOpenDisplay       func(uintptr) uintptr
	xCloseDisplay      func(uintptr) int32
	xDefaultRootWindow func(uintptr) uint64
	xQueryTree         func(uintptr, uint64, *uint64, *uint64, **uint64, *uint32) int32
	xInternAtom        func(uintptr, string, int32) uint64
	xGetWindowProperty func(uintptr, uint64, uint64, int64, int64, int32, uint64, *uint64, *int32, *uint64, *uint64, **byte) int32
	xGetGeometry       func(uintptr, uint64, *uint64, *int32, *int32, *uint32, *uint32, *uint32, *uint32) int32
	xResizeWindow      func(uintptr, uint64, uint32, uint32) int32
	xFlush             func(uintptr) int32
	xFree              func(unsafe.Pointer) int32
)

func loadX11() error {
	x11Once.Do(func() {
		xl, err := purego.Dlopen("libX11.so.6", purego.RTLD_NOW|purego.RTLD_LOCAL)
		if err != nil {
			x11InitErr = fmt.Errorf("dlopen libX11.so.6: %w", err)
			return
		}
		purego.RegisterLibFunc(&xOpenDisplay, xl, "XOpenDisplay")
		purego.RegisterLibFunc(&xCloseDisplay, xl, "XCloseDisplay")
		purego.RegisterLibFunc(&xDefaultRootWindow, xl, "XDefaultRootWindow")
		purego.RegisterLibFunc(&xQueryTree, xl, "XQueryTree")
		purego.RegisterLibFunc(&xInternAtom, xl, "XInternAtom")
		purego.RegisterLibFunc(&xGetWindowProperty, xl, "XGetWindowProperty")
		purego.RegisterLibFunc(&xGetGeometry, xl, "XGetGeometry")
		purego.RegisterLibFunc(&xResizeWindow, xl, "XResizeWindow")
		purego.RegisterLibFunc(&xFlush, xl, "XFlush")
		purego.RegisterLibFunc(&xFree, xl, "XFree")
	})
	return x11InitErr
}

func resizeNativeWindow(title string, curLogicalW, width, height float32) error {
	if isWaylandSession() || os.Getenv("DISPLAY") == "" {
		return fmt.Errorf("X11 resize requires DISPLAY without active Wayland session")
	}
	if err := loadX11(); err != nil {
		return err
	}

	dpy := xOpenDisplay(0)
	if dpy == 0 {
		return fmt.Errorf("XOpenDisplay returned nil for %q", os.Getenv("DISPLAY"))
	}
	defer xCloseDisplay(dpy)

	const (
		xaWMName        = uint64(39)
		anyPropertyType = uint64(0)
	)
	netWMName := xInternAtom(dpy, "_NET_WM_NAME", 1)

	readProp := func(w, prop uint64) string {
		if prop == 0 {
			return ""
		}
		var typ, nitems, after uint64
		var format int32
		var data *byte
		xGetWindowProperty(dpy, w, prop, 0, 1024, 0, anyPropertyType, &typ, &format, &nitems, &after, &data)
		if data == nil {
			return ""
		}
		defer xFree(unsafe.Pointer(data))
		if format != 8 || nitems == 0 {
			return ""
		}
		return strings.TrimRight(string(unsafe.Slice(data, int(nitems))), "\x00")
	}

	var find func(w uint64, depth int) uint64
	find = func(w uint64, depth int) uint64 {
		if depth > 6 {
			return 0
		}
		if readProp(w, netWMName) == title || readProp(w, xaWMName) == title {
			return w
		}
		var root, parent uint64
		var children *uint64
		var n uint32
		if xQueryTree(dpy, w, &root, &parent, &children, &n) == 0 || children == nil {
			return 0
		}
		slice := append([]uint64(nil), unsafe.Slice(children, n)...)
		xFree(unsafe.Pointer(children))
		for _, c := range slice {
			if match := find(c, depth+1); match != 0 {
				return match
			}
		}
		return 0
	}

	root := xDefaultRootWindow(dpy)
	win := find(root, 0)
	if win == 0 {
		return fmt.Errorf("X11 window %q not found on display %q", title, os.Getenv("DISPLAY"))
	}
	scale := 1.0
	if curLogicalW > 0 {
		var r uint64
		var x, y int32
		var pw, ph, b, d uint32
		if xGetGeometry(dpy, win, &r, &x, &y, &pw, &ph, &b, &d) != 0 && pw > 0 {
			if s := float64(pw) / float64(curLogicalW); s > 0.5 && s < 8 {
				scale = s
			}
		}
	}
	xResizeWindow(dpy, win, uint32(math.Round(float64(width)*scale)), uint32(math.Round(float64(height)*scale)))
	xFlush(dpy)
	return nil
}
