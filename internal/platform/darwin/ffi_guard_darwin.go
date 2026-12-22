//go:build darwin && !ios && arm64

package darwin

import (
	"fmt"

	"github.com/ebitengine/purego/objc"

	"github.com/linuxsong/ambi/internal/platform"
)

func registerClassGuarded(name string, superclass objc.Class, protocols []*objc.Protocol, methods []objc.MethodDef) (objc.Class, error) {
	if len(methods) == 0 {
		return objc.RegisterClass(name, superclass, protocols, nil, nil)
	}
	wrapped := make([]objc.MethodDef, len(methods))
	for i, m := range methods {
		wrapped[i] = objc.MethodDef{
			Cmd: m.Cmd,
			Fn:  wrapObjCMethod(m.Fn),
		}
	}
	return objc.RegisterClass(name, superclass, protocols, nil, wrapped)
}

func addMethodGuarded(cls objc.Class, selector objc.SEL, fn any, encoding string) bool {
	return cls.AddMethod(selector, objc.NewIMP(wrapObjCMethod(fn)), encoding)
}

func newGuardedBlock(fn any) objc.Block {
	return objc.NewBlock(wrapObjCBlock(fn))
}

func guardPresentSwizzle(fn func(objc.ID, objc.SEL)) func(objc.ID, objc.SEL) {
	return func(self objc.ID, cmd objc.SEL) {
		if platform.ActiveFFITripped() {
			return
		}
		defer func() {
			if r := recover(); r != nil {
				platform.CatchActiveFFIPanic(r)
			}
		}()
		fn(self, cmd)
	}
}

func setNotFoundRange(actual *nsRange) {
	if actual != nil {
		*actual = nsRange{Location: nsNotFound}
	}
}

func wrapWebDecisionMethod(fn func(objc.ID, objc.SEL, objc.ID, objc.ID, objc.Block, *bool)) func(objc.ID, objc.SEL, objc.ID, objc.ID, objc.Block) {
	return func(self objc.ID, cmd objc.SEL, webView, arg objc.ID, decision objc.Block) {
		var called bool
		defer func() {
			if r := recover(); r != nil {
				platform.CatchActiveFFIPanic(r)
				if !called {
					called = true
					webDecision(decision, false)
				}
			}
		}()
		if platform.ActiveFFITripped() {
			called = true
			webDecision(decision, false)
			return
		}
		fn(self, cmd, webView, arg, decision, &called)
	}
}

func wrapWebDialogMethod(kind webRequestKind, fn func(objc.ID, objc.SEL, objc.ID, objc.ID, objc.ID, objc.Block, *uint64)) func(objc.ID, objc.SEL, objc.ID, objc.ID, objc.ID, objc.Block) {
	return func(self objc.ID, cmd objc.SEL, webView, message, frame objc.ID, handler objc.Block) {
		var reqID uint64
		defer func() {
			if r := recover(); r != nil {
				platform.CatchActiveFFIPanic(r)
				completeWebRequestOnAbort(self, kind, handler, reqID)
			}
		}()
		if platform.ActiveFFITripped() {
			webCallHandler(kind, handler, false, "", nil)
			return
		}
		fn(self, cmd, webView, message, frame, handler, &reqID)
	}
}

func wrapWebPromptMethod(fn func(objc.ID, objc.SEL, objc.ID, objc.ID, objc.ID, objc.ID, objc.Block, *uint64)) func(objc.ID, objc.SEL, objc.ID, objc.ID, objc.ID, objc.ID, objc.Block) {
	return func(self objc.ID, cmd objc.SEL, webView, message, defaultText, frame objc.ID, handler objc.Block) {
		var reqID uint64
		defer func() {
			if r := recover(); r != nil {
				platform.CatchActiveFFIPanic(r)
				completeWebRequestOnAbort(self, webRequestPrompt, handler, reqID)
			}
		}()
		if platform.ActiveFFITripped() {
			webCallHandler(webRequestPrompt, handler, false, "", nil)
			return
		}
		fn(self, cmd, webView, message, defaultText, frame, handler, &reqID)
	}
}

func completeWebRequestOnAbort(self objc.ID, kind webRequestKind, handler objc.Block, reqID uint64) {
	if reqID != 0 {
		if h := webDelegates[self]; h != nil {
			h.reply(reqID, false, "", nil)
			return
		}
	}
	webCallHandler(kind, handler, false, "", nil)
}

func wrapUNWillPresentMethod(fn func(objc.ID, objc.SEL, objc.ID, objc.ID, objc.ID, *bool)) func(objc.ID, objc.SEL, objc.ID, objc.ID, objc.ID) {
	return func(self objc.ID, cmd objc.SEL, center, notification, handler objc.ID) {
		var called bool
		defer func() {
			if r := recover(); r != nil {
				platform.CatchActiveFFIPanic(r)
				if !called {
					called = true
					invokeForeignBlock(uintptr(handler), 0)
				}
			}
		}()
		if platform.ActiveFFITripped() {
			called = true
			invokeForeignBlock(uintptr(handler), 0)
			return
		}
		fn(self, cmd, center, notification, handler, &called)
	}
}

func wrapUNDidReceiveMethod(fn func(objc.ID, objc.SEL, objc.ID, objc.ID, objc.ID, *bool)) func(objc.ID, objc.SEL, objc.ID, objc.ID, objc.ID) {
	return func(self objc.ID, cmd objc.SEL, center, response, handler objc.ID) {
		var called bool
		defer func() {
			if r := recover(); r != nil {
				platform.CatchActiveFFIPanic(r)
				if !called {
					called = true
					invokeForeignBlock(uintptr(handler))
				}
			}
		}()
		if platform.ActiveFFITripped() {
			called = true
			invokeForeignBlock(uintptr(handler))
			return
		}
		fn(self, cmd, center, response, handler, &called)
	}
}

func wrapObjCBlock(fn any) any {
	switch f := fn.(type) {
	case func(objc.Block):
		return func(b objc.Block) {
			if platform.ActiveFFITripped() {
				return
			}
			defer func() {
				if r := recover(); r != nil {
					platform.CatchActiveFFIPanic(r)
				}
			}()
			f(b)
		}
	case func(objc.Block, int64):
		return func(b objc.Block, a0 int64) {
			if platform.ActiveFFITripped() {
				return
			}
			defer func() {
				if r := recover(); r != nil {
					platform.CatchActiveFFIPanic(r)
				}
			}()
			f(b, a0)
		}
	case func(objc.Block, objc.ID):
		return func(b objc.Block, a0 objc.ID) {
			if platform.ActiveFFITripped() {
				return
			}
			defer func() {
				if r := recover(); r != nil {
					platform.CatchActiveFFIPanic(r)
				}
			}()
			f(b, a0)
		}
	case func(objc.Block, bool, objc.ID):
		return func(b objc.Block, a0 bool, a1 objc.ID) {
			if platform.ActiveFFITripped() {
				return
			}
			defer func() {
				if r := recover(); r != nil {
					platform.CatchActiveFFIPanic(r)
				}
			}()
			f(b, a0, a1)
		}
	case func(objc.Block, objc.ID, objc.ID):
		return func(b objc.Block, a0, a1 objc.ID) {
			if platform.ActiveFFITripped() {
				return
			}
			defer func() {
				if r := recover(); r != nil {
					platform.CatchActiveFFIPanic(r)
				}
			}()
			f(b, a0, a1)
		}
	default:
		panic(fmt.Sprintf("darwin: unsupported Objective-C block signature %T", fn))
	}
}

func wrapObjCMethod(fn any) any {
	switch f := fn.(type) {
	case func(objc.ID, objc.SEL):
		return guardPresentSwizzle(f)
	case func(objc.ID, objc.SEL) bool:
		return func(self objc.ID, cmd objc.SEL) bool {
			if platform.ActiveFFITripped() {
				return false
			}
			defer func() {
				if r := recover(); r != nil {
					platform.CatchActiveFFIPanic(r)
				}
			}()
			return f(self, cmd)
		}
	case func(objc.ID, objc.SEL) objc.ID:
		return func(self objc.ID, cmd objc.SEL) objc.ID {
			if platform.ActiveFFITripped() {
				return 0
			}
			defer func() {
				if r := recover(); r != nil {
					platform.CatchActiveFFIPanic(r)
				}
			}()
			return f(self, cmd)
		}
	case func(objc.ID, objc.SEL) uint64:
		return func(self objc.ID, cmd objc.SEL) uint64 {
			if platform.ActiveFFITripped() {
				return 0
			}
			defer func() {
				if r := recover(); r != nil {
					platform.CatchActiveFFIPanic(r)
				}
			}()
			return f(self, cmd)
		}
	case func(objc.ID, objc.SEL) int64:
		return func(self objc.ID, cmd objc.SEL) int64 {
			if platform.ActiveFFITripped() {
				return 0
			}
			defer func() {
				if r := recover(); r != nil {
					platform.CatchActiveFFIPanic(r)
				}
			}()
			return f(self, cmd)
		}
	case func(objc.ID, objc.SEL) nsRange:
		return func(self objc.ID, cmd objc.SEL) (ret nsRange) {
			if platform.ActiveFFITripped() {
				return nsRange{Location: nsNotFound}
			}
			defer func() {
				if r := recover(); r != nil {
					ret = nsRange{Location: nsNotFound}
					platform.CatchActiveFFIPanic(r)
				}
			}()
			return f(self, cmd)
		}
	case func(objc.ID, objc.SEL, objc.ID):
		return func(self objc.ID, cmd objc.SEL, a0 objc.ID) {
			if platform.ActiveFFITripped() {
				return
			}
			defer func() {
				if r := recover(); r != nil {
					platform.CatchActiveFFIPanic(r)
				}
			}()
			f(self, cmd, a0)
		}
	case func(objc.ID, objc.SEL, objc.SEL):
		return func(self objc.ID, cmd objc.SEL, a0 objc.SEL) {
			if platform.ActiveFFITripped() {
				return
			}
			defer func() {
				if r := recover(); r != nil {
					platform.CatchActiveFFIPanic(r)
				}
			}()
			f(self, cmd, a0)
		}
	case func(objc.ID, objc.SEL, bool):
		return func(self objc.ID, cmd objc.SEL, a0 bool) {
			if platform.ActiveFFITripped() {
				return
			}
			defer func() {
				if r := recover(); r != nil {
					platform.CatchActiveFFIPanic(r)
				}
			}()
			f(self, cmd, a0)
		}
	case func(objc.ID, objc.SEL, nsRange):
		return func(self objc.ID, cmd objc.SEL, a0 nsRange) {
			if platform.ActiveFFITripped() {
				return
			}
			defer func() {
				if r := recover(); r != nil {
					platform.CatchActiveFFIPanic(r)
				}
			}()
			f(self, cmd, a0)
		}
	case func(objc.ID, objc.SEL, objc.ID) bool:
		return func(self objc.ID, cmd objc.SEL, a0 objc.ID) bool {
			if platform.ActiveFFITripped() {
				return false
			}
			defer func() {
				if r := recover(); r != nil {
					platform.CatchActiveFFIPanic(r)
				}
			}()
			return f(self, cmd, a0)
		}
	case func(objc.ID, objc.SEL, objc.ID) uint64:
		return func(self objc.ID, cmd objc.SEL, a0 objc.ID) uint64 {
			if platform.ActiveFFITripped() {
				return 0
			}
			defer func() {
				if r := recover(); r != nil {
					platform.CatchActiveFFIPanic(r)
				}
			}()
			return f(self, cmd, a0)
		}
	case func(objc.ID, objc.SEL, objc.ID) objc.ID:
		return func(self objc.ID, cmd objc.SEL, a0 objc.ID) objc.ID {
			if platform.ActiveFFITripped() {
				return 0
			}
			defer func() {
				if r := recover(); r != nil {
					platform.CatchActiveFFIPanic(r)
				}
			}()
			return f(self, cmd, a0)
		}
	case func(objc.ID, objc.SEL, nsPoint) objc.ID:
		return func(self objc.ID, cmd objc.SEL, a0 nsPoint) objc.ID {
			if platform.ActiveFFITripped() {
				return 0
			}
			defer func() {
				if r := recover(); r != nil {
					platform.CatchActiveFFIPanic(r)
				}
			}()
			return f(self, cmd, a0)
		}
	case func(objc.ID, objc.SEL, nsPoint) uint64:
		return func(self objc.ID, cmd objc.SEL, a0 nsPoint) (ret uint64) {
			if platform.ActiveFFITripped() {
				return nsNotFound
			}
			defer func() {
				if r := recover(); r != nil {
					ret = nsNotFound
					platform.CatchActiveFFIPanic(r)
				}
			}()
			return f(self, cmd, a0)
		}
	case func(objc.ID, objc.SEL, nsPoint) nsRange:
		return func(self objc.ID, cmd objc.SEL, a0 nsPoint) (ret nsRange) {
			if platform.ActiveFFITripped() {
				return nsRange{Location: nsNotFound}
			}
			defer func() {
				if r := recover(); r != nil {
					ret = nsRange{Location: nsNotFound}
					platform.CatchActiveFFIPanic(r)
				}
			}()
			return f(self, cmd, a0)
		}
	case func(objc.ID, objc.SEL, int64) int64:
		return func(self objc.ID, cmd objc.SEL, a0 int64) int64 {
			if platform.ActiveFFITripped() {
				return 0
			}
			defer func() {
				if r := recover(); r != nil {
					platform.CatchActiveFFIPanic(r)
				}
			}()
			return f(self, cmd, a0)
		}
	case func(objc.ID, objc.SEL, int64) nsRange:
		return func(self objc.ID, cmd objc.SEL, a0 int64) (ret nsRange) {
			if platform.ActiveFFITripped() {
				return nsRange{Location: nsNotFound}
			}
			defer func() {
				if r := recover(); r != nil {
					ret = nsRange{Location: nsNotFound}
					platform.CatchActiveFFIPanic(r)
				}
			}()
			return f(self, cmd, a0)
		}
	case func(objc.ID, objc.SEL, nsRange) objc.ID:
		return func(self objc.ID, cmd objc.SEL, a0 nsRange) objc.ID {
			if platform.ActiveFFITripped() {
				return 0
			}
			defer func() {
				if r := recover(); r != nil {
					platform.CatchActiveFFIPanic(r)
				}
			}()
			return f(self, cmd, a0)
		}
	case func(objc.ID, objc.SEL, nsRange) nsRect:
		return func(self objc.ID, cmd objc.SEL, a0 nsRange) nsRect {
			if platform.ActiveFFITripped() {
				return nsRect{}
			}
			defer func() {
				if r := recover(); r != nil {
					platform.CatchActiveFFIPanic(r)
				}
			}()
			return f(self, cmd, a0)
		}
	case func(objc.ID, objc.SEL, objc.ID, objc.ID):
		return func(self objc.ID, cmd objc.SEL, a0, a1 objc.ID) {
			if platform.ActiveFFITripped() {
				return
			}
			defer func() {
				if r := recover(); r != nil {
					platform.CatchActiveFFIPanic(r)
				}
			}()
			f(self, cmd, a0, a1)
		}
	case func(objc.ID, objc.SEL, objc.ID, bool) bool:
		return func(self objc.ID, cmd objc.SEL, a0 objc.ID, a1 bool) bool {
			if platform.ActiveFFITripped() {
				return false
			}
			defer func() {
				if r := recover(); r != nil {
					platform.CatchActiveFFIPanic(r)
				}
			}()
			return f(self, cmd, a0, a1)
		}
	case func(objc.ID, objc.SEL, objc.ID, nsRect) bool:
		return func(self objc.ID, cmd objc.SEL, a0 objc.ID, a1 nsRect) bool {
			if platform.ActiveFFITripped() {
				return false
			}
			defer func() {
				if r := recover(); r != nil {
					platform.CatchActiveFFIPanic(r)
				}
			}()
			return f(self, cmd, a0, a1)
		}
	case func(objc.ID, objc.SEL, objc.ID, nsSize) nsSize:
		return func(self objc.ID, cmd objc.SEL, a0 objc.ID, proposed nsSize) (ret nsSize) {
			if platform.ActiveFFITripped() {
				return proposed
			}
			defer func() {
				if r := recover(); r != nil {
					ret = proposed
					platform.CatchActiveFFIPanic(r)
				}
			}()
			return f(self, cmd, a0, proposed)
		}
	case func(objc.ID, objc.SEL, nsRect, objc.ID) nsRect:
		return func(self objc.ID, cmd objc.SEL, frameRect nsRect, screen objc.ID) (ret nsRect) {
			if platform.ActiveFFITripped() {
				return frameRect
			}
			defer func() {
				if r := recover(); r != nil {
					ret = frameRect
					platform.CatchActiveFFIPanic(r)
				}
			}()
			return f(self, cmd, frameRect, screen)
		}
	case func(objc.ID, objc.SEL, objc.ID, objc.ID) objc.ID:
		return func(self objc.ID, cmd objc.SEL, a0, a1 objc.ID) objc.ID {
			if platform.ActiveFFITripped() {
				return 0
			}
			defer func() {
				if r := recover(); r != nil {
					platform.CatchActiveFFIPanic(r)
				}
			}()
			return f(self, cmd, a0, a1)
		}
	case func(objc.ID, objc.SEL, objc.ID, nsRange):
		return func(self objc.ID, cmd objc.SEL, a0 objc.ID, a1 nsRange) {
			if platform.ActiveFFITripped() {
				return
			}
			defer func() {
				if r := recover(); r != nil {
					platform.CatchActiveFFIPanic(r)
				}
			}()
			f(self, cmd, a0, a1)
		}
	case func(objc.ID, objc.SEL, objc.ID, nsRange, nsRange):
		return func(self objc.ID, cmd objc.SEL, a0 objc.ID, a1, a2 nsRange) {
			if platform.ActiveFFITripped() {
				return
			}
			defer func() {
				if r := recover(); r != nil {
					platform.CatchActiveFFIPanic(r)
				}
			}()
			f(self, cmd, a0, a1, a2)
		}
	case func(objc.ID, objc.SEL, nsRange, *nsRange) objc.ID:
		return func(self objc.ID, cmd objc.SEL, a0 nsRange, actual *nsRange) objc.ID {
			if platform.ActiveFFITripped() {
				setNotFoundRange(actual)
				return 0
			}
			defer func() {
				if r := recover(); r != nil {
					setNotFoundRange(actual)
					platform.CatchActiveFFIPanic(r)
				}
			}()
			return f(self, cmd, a0, actual)
		}
	case func(objc.ID, objc.SEL, nsRange, *nsRange) nsRect:
		return func(self objc.ID, cmd objc.SEL, a0 nsRange, actual *nsRange) nsRect {
			if platform.ActiveFFITripped() {
				setNotFoundRange(actual)
				return nsRect{}
			}
			defer func() {
				if r := recover(); r != nil {
					setNotFoundRange(actual)
					platform.CatchActiveFFIPanic(r)
				}
			}()
			return f(self, cmd, a0, actual)
		}
	case func(objc.ID, objc.SEL, objc.ID, objc.ID, objc.ID):
		return func(self objc.ID, cmd objc.SEL, a0, a1, a2 objc.ID) {
			if platform.ActiveFFITripped() {
				return
			}
			defer func() {
				if r := recover(); r != nil {
					platform.CatchActiveFFIPanic(r)
				}
			}()
			f(self, cmd, a0, a1, a2)
		}
	case func(objc.ID, objc.SEL, objc.ID, objc.ID, uintptr) objc.ID:
		return func(self objc.ID, cmd objc.SEL, a0, a1 objc.ID, a2 uintptr) objc.ID {
			if platform.ActiveFFITripped() {
				return 0
			}
			defer func() {
				if r := recover(); r != nil {
					platform.CatchActiveFFIPanic(r)
				}
			}()
			return f(self, cmd, a0, a1, a2)
		}
	case func(objc.ID, objc.SEL, objc.ID, objc.ID, objc.ID, uintptr):
		return func(self objc.ID, cmd objc.SEL, a0, a1, a2 objc.ID, a3 uintptr) {
			if platform.ActiveFFITripped() {
				return
			}
			defer func() {
				if r := recover(); r != nil {
					platform.CatchActiveFFIPanic(r)
				}
			}()
			f(self, cmd, a0, a1, a2, a3)
		}
	case func(objc.ID, objc.SEL, objc.ID, objc.ID, objc.ID, objc.ID) objc.ID:
		return func(self objc.ID, cmd objc.SEL, a0, a1, a2, a3 objc.ID) objc.ID {
			if platform.ActiveFFITripped() {
				return 0
			}
			defer func() {
				if r := recover(); r != nil {
					platform.CatchActiveFFIPanic(r)
				}
			}()
			return f(self, cmd, a0, a1, a2, a3)
		}
	default:
		panic(fmt.Sprintf("darwin: unsupported Objective-C method signature %T", fn))
	}
}
