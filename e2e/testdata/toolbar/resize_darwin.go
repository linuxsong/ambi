//go:build darwin && !ios

package main

import (
	"fmt"
	"runtime"
	"unsafe"

	"github.com/ebitengine/purego/objc"
)

type nsSize struct {
	W, H float64
}

func nsString(s string) objc.ID {
	const utf8Encoding = uint64(4)
	cls := objc.ID(objc.GetClass("NSString"))
	b := []byte(s)
	var p unsafe.Pointer
	if len(b) > 0 {
		p = unsafe.Pointer(&b[0])
	}
	str := cls.Send(objc.RegisterName("alloc")).
		Send(objc.RegisterName("initWithBytes:length:encoding:"), p, uint64(len(b)), utf8Encoding)
	runtime.KeepAlive(b)
	return str.Send(objc.RegisterName("autorelease"))
}

func resizeNativeWindow(title string, _ float32, width, height float32) error {
	pool := objc.ID(objc.GetClass("NSAutoreleasePool")).Send(objc.RegisterName("new"))
	defer pool.Send(objc.RegisterName("drain"))

	nsApp := objc.ID(objc.GetClass("NSApplication")).Send(objc.RegisterName("sharedApplication"))
	wins := nsApp.Send(objc.RegisterName("windows"))
	count := uint64(wins.Send(objc.RegisterName("count")))
	target := nsString(title)
	selObjAt := objc.RegisterName("objectAtIndex:")
	selTitle := objc.RegisterName("title")
	selEq := objc.RegisterName("isEqualToString:")
	selSetSize := objc.RegisterName("setContentSize:")

	for i := range count {
		w := wins.Send(selObjAt, i)
		wt := w.Send(selTitle)
		if wt != 0 && uint8(wt.Send(selEq, target)) != 0 {
			w.Send(selSetSize, nsSize{W: float64(width), H: float64(height)})
			return nil
		}
	}
	return fmt.Errorf("darwin window %q not found for resize", title)
}
