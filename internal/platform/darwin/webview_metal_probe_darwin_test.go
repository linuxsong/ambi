//go:build darwin && !ios && arm64

package darwin

import (
	"testing"

	"github.com/ebitengine/purego"
	"github.com/ebitengine/purego/objc"
)

// metalProbe observes calls only during the measured frame, on the main
// thread. The original implementations still perform all presentation.
type metalProbe struct {
	frame *metalProbeFrame
}

type metalProbeFrame struct {
	BeforeRender, AtNextDrawable                             bool
	Acquires, DrawablePresents, BufferPresents               int
	Depth, GeometryDepth, MarkerDepth, PresentDepth, Flushes int
}

func installMetalProbe(t *testing.T, w *window) *metalProbe {
	t.Helper()
	lib, err := purego.Dlopen(pathObjC, purego.RTLD_NOW|purego.RTLD_GLOBAL)
	if err != nil {
		t.Fatal(err)
	}
	var objectClass func(objc.ID) objc.ID
	var getMethod func(objc.ID, objc.SEL) uintptr
	var getIMP func(uintptr) uintptr
	var setIMP func(uintptr, uintptr) uintptr
	purego.RegisterLibFunc(&objectClass, lib, "object_getClass")
	purego.RegisterLibFunc(&getMethod, lib, "class_getInstanceMethod")
	purego.RegisterLibFunc(&getIMP, lib, "method_getImplementation")
	purego.RegisterLibFunc(&setIMP, lib, "method_setImplementation")
	sys, err := purego.Dlopen(pathSystem, purego.RTLD_NOW|purego.RTLD_GLOBAL)
	if err != nil {
		t.Fatal(err)
	}
	var onMainThread func() int32
	purego.RegisterLibFunc(&onMainThread, sys, "pthread_main_np")
	p := &metalProbe{}
	current := func() *metalProbeFrame {
		if onMainThread() != 0 {
			return p.frame
		}
		return nil
	}
	var restore []func()
	swap := func(cls objc.ID, name string, original, callback any) {
		m := getMethod(cls, sel(name))
		if m == 0 {
			panic("Metal probe: missing selector " + name)
		}
		old := getIMP(m)
		purego.RegisterFunc(original, old)
		setIMP(m, purego.NewCallback(callback))
		restore = append(restore, func() { setIMP(m, old) })
	}
	onMain(t, func() {
		layer := w.layer
		drawable := send(layer, "nextDrawable")
		if drawable == 0 {
			panic("Metal probe: no drawable")
		}
		drawableClass := objectClass(drawable)
		q := send(send(layer, "device"), "newCommandQueue")
		defer send(q, "release")
		buffer := send(q, "commandBuffer")
		if buffer == 0 {
			panic("Metal probe: no command buffer")
		}
		var next func(objc.ID, objc.SEL) objc.ID
		swap(objectClass(layer), "nextDrawable", &next, func(self objc.ID, cmd objc.SEL) objc.ID {
			if f := current(); f != nil && self == layer {
				f.Acquires++
				f.AtNextDrawable = sendBool(self, "presentsWithTransaction")
			}
			return next(self, cmd)
		})
		var present func(objc.ID, objc.SEL)
		swap(drawableClass, "present", &present, func(self objc.ID, cmd objc.SEL) {
			if f := current(); f != nil {
				f.DrawablePresents++
				f.PresentDepth = f.Depth
			}
			present(self, cmd)
		})
		var bufferPresent func(objc.ID, objc.SEL, objc.ID)
		swap(objectClass(buffer), "presentDrawable:", &bufferPresent, func(self objc.ID, cmd objc.SEL, d objc.ID) {
			if f := current(); f != nil {
				f.BufferPresents++
			}
			bufferPresent(self, cmd, d)
		})
		tx := objectClass(class("CATransaction"))
		var begin, commit, flush func(objc.ID, objc.SEL)
		swap(tx, "begin", &begin, func(self objc.ID, cmd objc.SEL) {
			begin(self, cmd)
			if f := current(); f != nil {
				f.Depth++
			}
		})
		swap(tx, "commit", &commit, func(self objc.ID, cmd objc.SEL) {
			commit(self, cmd)
			if f := current(); f != nil {
				f.Depth--
			}
		})
		swap(tx, "flush", &flush, func(self objc.ID, cmd objc.SEL) {
			if f := current(); f != nil {
				f.Flushes++
			}
			flush(self, cmd)
		})
	})
	t.Cleanup(func() {
		onMain(t, func() {
			for i := len(restore) - 1; i >= 0; i-- {
				restore[i]()
			}
		})
	})
	return p
}
