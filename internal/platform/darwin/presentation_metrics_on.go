//go:build darwin && !ios && arm64 && ambi_metrics

package darwin

import (
	"sync"
	"sync/atomic"
	"time"

	"github.com/ebitengine/purego"
	"github.com/ebitengine/purego/objc"

	"github.com/linuxsong/ambi/internal/platform"
)

type appPresentationState struct {
	feedbackQueue      presentationFeedbackQueue
	feedbackBuf        []queuedPresentationFeedback
	wakeFeedbackFn     func()
	drainFeedbackFn    func()
	dispatchFeedbackFn func(uint64, platform.PresentationFeedback)
}

type windowPresentationState struct {
	token  uint64
	binder *layerBinder
}

var (
	clsMetalLayer       objc.Class // AmbiMetalLayer : CAMetalLayer (pre-bound presentation feedback)
	metalLayerBinders   layerBinderRegistry
	metalLayerSlotsOnce sync.Once
	metalMediaClock     mediaClockConverter

	selNextDrawable        objc.SEL
	selAddPresentedHandler objc.SEL
	selPresentedTime       objc.SEL
	selRespondsToSelector  objc.SEL
	msgAddPresentedHandler func(id objc.ID, sel objc.SEL, block objc.Block)
	msgBoolSEL             func(id objc.ID, sel objc.SEL, arg objc.SEL) bool

	tokenWindows    = map[uint64]*window{}
	nextWindowToken atomic.Uint64
	feedbackAppsMu  sync.RWMutex
	feedbackApps    = map[uint64]*app{}
)

func initPresentationRuntime(msgSend uintptr) {
	selNextDrawable = sel("nextDrawable")
	selAddPresentedHandler = sel("addPresentedHandler:")
	selPresentedTime = sel("presentedTime")
	selRespondsToSelector = sel("respondsToSelector:")
	purego.RegisterFunc(&msgAddPresentedHandler, msgSend)
	purego.RegisterFunc(&msgBoolSEL, msgSend)
}

func registerMetalPresentationClass(reg func(name, super string, methods []objc.MethodDef) objc.Class) {
	clsMetalLayer = reg("AmbiMetalLayer", "CAMetalLayer", []objc.MethodDef{
		{Cmd: selNextDrawable, Fn: func(self objc.ID, cmd objc.SEL) objc.ID {
			probe := presentProbe
			if metalLayerPendingBindings.Load() == 0 && probe == nil {
				return msgSuperRetID(&objcSuper{receiver: self, class: clsMetalLayer}, cmd)
			}
			var b *layerBinder
			var frameID uint64
			if metalLayerPendingBindings.Load() != 0 {
				if b = metalLayerBinders.lookup(uintptr(self)); b != nil {
					frameID = b.takePending()
				}
			}
			var start time.Time
			if probe != nil {
				start = time.Now()
			}
			drawable := msgSuperRetID(&objcSuper{receiver: self, class: clsMetalLayer}, cmd)
			if probe != nil && drawable != 0 {
				probe.acquired(frameID, drawable, start, time.Now())
			}
			if drawable != 0 && b != nil && frameID != 0 {
				if s := ensureMetalLayerSlots().acquireDrawable(b.windowToken, frameID, uintptr(drawable)); s != nil && s.handler != 0 {
					msgAddPresentedHandler(drawable, selAddPresentedHandler, objc.Block(s.handler))
				}
			}
			return drawable
		}},
	})
}

func createWindowMetalLayer(panel *trayPanel) objc.ID {
	if panel == nil {
		ensureMetalLayerSlots()
		metalMediaClock.ensure(caCurrentMediaTime)
		return send(objc.ID(clsMetalLayer), "layer")
	}
	return send(class("CAMetalLayer"), "layer")
}

func ensureMetalLayerSlots() *presentSlotPool {
	metalLayerSlotsOnce.Do(func() {
		metalLayerSlots = newPresentSlotPool(presentSlotStaticCap, presentSlotSlowCap, func(s *presentSlot) uintptr {
			block := objc.NewBlock(func(_ objc.Block, drawable objc.ID) {
				onMetalDrawablePresented(s, drawable)
			})
			return uintptr(block)
		})
	})
	return metalLayerSlots
}

func onMetalDrawablePresented(s *presentSlot, drawable objc.ID) {
	var rawTime float64
	timed := drawable != 0 && msgBoolSEL(drawable, selRespondsToSelector, selPresentedTime)
	if timed {
		rawTime = msgF64(drawable, selPresentedTime)
	}
	hostNow := time.Now()
	winToken, frameID := s.consumeIfDrawable(uintptr(drawable))
	if winToken == 0 || frameID == 0 {
		return
	}
	a := lookupFeedbackApp(winToken)
	if a == nil {
		return
	}
	fb := platform.PresentationFeedback{FrameID: frameID}
	if timed && rawTime == 0 {
		// Metal calls the handler with presentedTime 0 for a drawable that
		// was never shown.
		fb.Discarded = true
	} else if at, ok := metalMediaClock.convert(hostNow, rawTime, caCurrentMediaTime); ok {
		fb.PresentedAt = at
	}
	a.enqueuePresentationFeedback(winToken, fb)
}

func allocateWindowToken() uint64 {
	return nextWindowToken.Add(1)
}

func registerFeedbackApp(token uint64, a *app) {
	if token == 0 || a == nil {
		return
	}
	feedbackAppsMu.Lock()
	feedbackApps[token] = a
	feedbackAppsMu.Unlock()
}

func unregisterFeedbackApp(token uint64) {
	if token == 0 {
		return
	}
	feedbackAppsMu.Lock()
	delete(feedbackApps, token)
	feedbackAppsMu.Unlock()
}

func lookupFeedbackApp(token uint64) *app {
	if token == 0 {
		return nil
	}
	feedbackAppsMu.RLock()
	a := feedbackApps[token]
	feedbackAppsMu.RUnlock()
	return a
}

func (a *app) initPresentationFeedback() {
	if presentProbe == nil {
		initPresentProbe()
	}
	a.drainFeedbackFn = a.drainPresentationFeedback
	a.wakeFeedbackFn = a.wakePresentationDrain
	a.dispatchFeedbackFn = a.dispatchPresentationFeedback
}

func (*app) finishPresentationFeedback() {
	finishPresentProbe()
}

func (a *app) wakePresentationDrain() {
	a.Post(a.drainFeedbackFn)
}

func (a *app) enqueuePresentationFeedback(windowToken uint64, fb platform.PresentationFeedback) {
	a.feedbackQueue.push(windowToken, fb, a.wakeFeedbackFn)
}

func (a *app) drainPresentationFeedback() {
	a.feedbackBuf = a.feedbackQueue.drain(a.feedbackBuf, a.dispatchFeedbackFn)
}

func (a *app) dispatchPresentationFeedback(windowToken uint64, fb platform.PresentationFeedback) {
	if !isMainThread() {
		return
	}
	w := tokenWindows[windowToken]
	if w == nil || w.closed || w.destroyed || w.panel != nil {
		return
	}
	if presentProbe != nil {
		presentProbe.feedback(fb)
	}
	if ph, ok := w.h.(platform.PresentationHandler); ok {
		ph.Presented(fb)
	}
}

func (w *window) registerPresentation() {
	if w.layer == 0 || w.panel != nil {
		return
	}
	w.token = allocateWindowToken()
	w.binder = &layerBinder{windowToken: w.token}
	tokenWindows[w.token] = w
	metalLayerBinders.register(uintptr(w.layer), w.binder)
	registerFeedbackApp(w.token, w.app)
}

func (w *window) unregisterPresentation() {
	if w.layer != 0 {
		metalLayerBinders.unregister(uintptr(w.layer))
	}
	if w.binder != nil {
		w.binder.PrepareAcquire(0)
	}
	if w.token != 0 {
		if metalLayerSlots != nil {
			metalLayerSlots.cancelWindow(w.token)
		}
		delete(tokenWindows, w.token)
		unregisterFeedbackApp(w.token)
		w.token = 0
	}
}

func (w *window) presentationBinder() platform.PresentationBinder {
	if w.panel == nil && w.binder != nil {
		return w.binder
	}
	return nil
}
