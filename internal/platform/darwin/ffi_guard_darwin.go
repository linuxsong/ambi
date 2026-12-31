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
		defer func() {
			if r := recover(); r != nil {
				platform.FatalFFIPanic(r)
			}
		}()
		fn(self, cmd)
	}
}

func wrapObjCBlock(fn any) any {
	switch f := fn.(type) {
	case func(objc.Block):
		return func(b objc.Block) {
			defer func() {
				if r := recover(); r != nil {
					platform.FatalFFIPanic(r)
				}
			}()
			f(b)
		}
	case func(objc.Block, int64):
		return func(b objc.Block, a0 int64) {
			defer func() {
				if r := recover(); r != nil {
					platform.FatalFFIPanic(r)
				}
			}()
			f(b, a0)
		}
	case func(objc.Block, objc.ID):
		return func(b objc.Block, a0 objc.ID) {
			defer func() {
				if r := recover(); r != nil {
					platform.FatalFFIPanic(r)
				}
			}()
			f(b, a0)
		}
	case func(objc.Block, bool, objc.ID):
		return func(b objc.Block, a0 bool, a1 objc.ID) {
			defer func() {
				if r := recover(); r != nil {
					platform.FatalFFIPanic(r)
				}
			}()
			f(b, a0, a1)
		}
	case func(objc.Block, objc.ID, objc.ID):
		return func(b objc.Block, a0, a1 objc.ID) {
			defer func() {
				if r := recover(); r != nil {
					platform.FatalFFIPanic(r)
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
			defer func() {
				if r := recover(); r != nil {
					platform.FatalFFIPanic(r)
				}
			}()
			return f(self, cmd)
		}
	case func(objc.ID, objc.SEL) objc.ID:
		return func(self objc.ID, cmd objc.SEL) objc.ID {
			defer func() {
				if r := recover(); r != nil {
					platform.FatalFFIPanic(r)
				}
			}()
			return f(self, cmd)
		}
	case func(objc.ID, objc.SEL) uint64:
		return func(self objc.ID, cmd objc.SEL) uint64 {
			defer func() {
				if r := recover(); r != nil {
					platform.FatalFFIPanic(r)
				}
			}()
			return f(self, cmd)
		}
	case func(objc.ID, objc.SEL) int64:
		return func(self objc.ID, cmd objc.SEL) int64 {
			defer func() {
				if r := recover(); r != nil {
					platform.FatalFFIPanic(r)
				}
			}()
			return f(self, cmd)
		}
	case func(objc.ID, objc.SEL) nsRange:
		return func(self objc.ID, cmd objc.SEL) nsRange {
			defer func() {
				if r := recover(); r != nil {
					platform.FatalFFIPanic(r)
				}
			}()
			return f(self, cmd)
		}
	case func(objc.ID, objc.SEL, objc.ID):
		return func(self objc.ID, cmd objc.SEL, a0 objc.ID) {
			defer func() {
				if r := recover(); r != nil {
					platform.FatalFFIPanic(r)
				}
			}()
			f(self, cmd, a0)
		}
	case func(objc.ID, objc.SEL, objc.SEL):
		return func(self objc.ID, cmd objc.SEL, a0 objc.SEL) {
			defer func() {
				if r := recover(); r != nil {
					platform.FatalFFIPanic(r)
				}
			}()
			f(self, cmd, a0)
		}
	case func(objc.ID, objc.SEL, bool):
		return func(self objc.ID, cmd objc.SEL, a0 bool) {
			defer func() {
				if r := recover(); r != nil {
					platform.FatalFFIPanic(r)
				}
			}()
			f(self, cmd, a0)
		}
	case func(objc.ID, objc.SEL, nsRange):
		return func(self objc.ID, cmd objc.SEL, a0 nsRange) {
			defer func() {
				if r := recover(); r != nil {
					platform.FatalFFIPanic(r)
				}
			}()
			f(self, cmd, a0)
		}
	case func(objc.ID, objc.SEL, objc.ID) bool:
		return func(self objc.ID, cmd objc.SEL, a0 objc.ID) bool {
			defer func() {
				if r := recover(); r != nil {
					platform.FatalFFIPanic(r)
				}
			}()
			return f(self, cmd, a0)
		}
	case func(objc.ID, objc.SEL, objc.ID) uint64:
		return func(self objc.ID, cmd objc.SEL, a0 objc.ID) uint64 {
			defer func() {
				if r := recover(); r != nil {
					platform.FatalFFIPanic(r)
				}
			}()
			return f(self, cmd, a0)
		}
	case func(objc.ID, objc.SEL, objc.ID) objc.ID:
		return func(self objc.ID, cmd objc.SEL, a0 objc.ID) objc.ID {
			defer func() {
				if r := recover(); r != nil {
					platform.FatalFFIPanic(r)
				}
			}()
			return f(self, cmd, a0)
		}
	case func(objc.ID, objc.SEL, nsPoint) objc.ID:
		return func(self objc.ID, cmd objc.SEL, a0 nsPoint) objc.ID {
			defer func() {
				if r := recover(); r != nil {
					platform.FatalFFIPanic(r)
				}
			}()
			return f(self, cmd, a0)
		}
	case func(objc.ID, objc.SEL, nsPoint) uint64:
		return func(self objc.ID, cmd objc.SEL, a0 nsPoint) uint64 {
			defer func() {
				if r := recover(); r != nil {
					platform.FatalFFIPanic(r)
				}
			}()
			return f(self, cmd, a0)
		}
	case func(objc.ID, objc.SEL, nsPoint) nsRange:
		return func(self objc.ID, cmd objc.SEL, a0 nsPoint) nsRange {
			defer func() {
				if r := recover(); r != nil {
					platform.FatalFFIPanic(r)
				}
			}()
			return f(self, cmd, a0)
		}
	case func(objc.ID, objc.SEL, int64) int64:
		return func(self objc.ID, cmd objc.SEL, a0 int64) int64 {
			defer func() {
				if r := recover(); r != nil {
					platform.FatalFFIPanic(r)
				}
			}()
			return f(self, cmd, a0)
		}
	case func(objc.ID, objc.SEL, int64) nsRange:
		return func(self objc.ID, cmd objc.SEL, a0 int64) nsRange {
			defer func() {
				if r := recover(); r != nil {
					platform.FatalFFIPanic(r)
				}
			}()
			return f(self, cmd, a0)
		}
	case func(objc.ID, objc.SEL, nsRange) objc.ID:
		return func(self objc.ID, cmd objc.SEL, a0 nsRange) objc.ID {
			defer func() {
				if r := recover(); r != nil {
					platform.FatalFFIPanic(r)
				}
			}()
			return f(self, cmd, a0)
		}
	case func(objc.ID, objc.SEL, nsRange) nsRect:
		return func(self objc.ID, cmd objc.SEL, a0 nsRange) nsRect {
			defer func() {
				if r := recover(); r != nil {
					platform.FatalFFIPanic(r)
				}
			}()
			return f(self, cmd, a0)
		}
	case func(objc.ID, objc.SEL, objc.ID, objc.ID):
		return func(self objc.ID, cmd objc.SEL, a0, a1 objc.ID) {
			defer func() {
				if r := recover(); r != nil {
					platform.FatalFFIPanic(r)
				}
			}()
			f(self, cmd, a0, a1)
		}
	case func(objc.ID, objc.SEL, objc.ID, bool) bool:
		return func(self objc.ID, cmd objc.SEL, a0 objc.ID, a1 bool) bool {
			defer func() {
				if r := recover(); r != nil {
					platform.FatalFFIPanic(r)
				}
			}()
			return f(self, cmd, a0, a1)
		}
	case func(objc.ID, objc.SEL, objc.ID, nsRect) bool:
		return func(self objc.ID, cmd objc.SEL, a0 objc.ID, a1 nsRect) bool {
			defer func() {
				if r := recover(); r != nil {
					platform.FatalFFIPanic(r)
				}
			}()
			return f(self, cmd, a0, a1)
		}
	case func(objc.ID, objc.SEL, objc.ID, nsSize) nsSize:
		return func(self objc.ID, cmd objc.SEL, a0 objc.ID, proposed nsSize) nsSize {
			defer func() {
				if r := recover(); r != nil {
					platform.FatalFFIPanic(r)
				}
			}()
			return f(self, cmd, a0, proposed)
		}
	case func(objc.ID, objc.SEL, nsRect, objc.ID) nsRect:
		return func(self objc.ID, cmd objc.SEL, frameRect nsRect, screen objc.ID) nsRect {
			defer func() {
				if r := recover(); r != nil {
					platform.FatalFFIPanic(r)
				}
			}()
			return f(self, cmd, frameRect, screen)
		}
	case func(objc.ID, objc.SEL, objc.ID, objc.ID) objc.ID:
		return func(self objc.ID, cmd objc.SEL, a0, a1 objc.ID) objc.ID {
			defer func() {
				if r := recover(); r != nil {
					platform.FatalFFIPanic(r)
				}
			}()
			return f(self, cmd, a0, a1)
		}
	case func(objc.ID, objc.SEL, objc.ID, nsRange):
		return func(self objc.ID, cmd objc.SEL, a0 objc.ID, a1 nsRange) {
			defer func() {
				if r := recover(); r != nil {
					platform.FatalFFIPanic(r)
				}
			}()
			f(self, cmd, a0, a1)
		}
	case func(objc.ID, objc.SEL, objc.ID, nsRange, nsRange):
		return func(self objc.ID, cmd objc.SEL, a0 objc.ID, a1, a2 nsRange) {
			defer func() {
				if r := recover(); r != nil {
					platform.FatalFFIPanic(r)
				}
			}()
			f(self, cmd, a0, a1, a2)
		}
	case func(objc.ID, objc.SEL, nsRange, *nsRange) objc.ID:
		return func(self objc.ID, cmd objc.SEL, a0 nsRange, actual *nsRange) objc.ID {
			defer func() {
				if r := recover(); r != nil {
					platform.FatalFFIPanic(r)
				}
			}()
			return f(self, cmd, a0, actual)
		}
	case func(objc.ID, objc.SEL, nsRange, *nsRange) nsRect:
		return func(self objc.ID, cmd objc.SEL, a0 nsRange, actual *nsRange) nsRect {
			defer func() {
				if r := recover(); r != nil {
					platform.FatalFFIPanic(r)
				}
			}()
			return f(self, cmd, a0, actual)
		}
	case func(objc.ID, objc.SEL, objc.ID, objc.ID, objc.ID):
		return func(self objc.ID, cmd objc.SEL, a0, a1, a2 objc.ID) {
			defer func() {
				if r := recover(); r != nil {
					platform.FatalFFIPanic(r)
				}
			}()
			f(self, cmd, a0, a1, a2)
		}
	case func(objc.ID, objc.SEL, objc.ID, objc.ID, objc.Block):
		return func(self objc.ID, cmd objc.SEL, a0, a1 objc.ID, a2 objc.Block) {
			defer func() {
				if r := recover(); r != nil {
					platform.FatalFFIPanic(r)
				}
			}()
			f(self, cmd, a0, a1, a2)
		}
	case func(objc.ID, objc.SEL, objc.ID, objc.ID, uintptr) objc.ID:
		return func(self objc.ID, cmd objc.SEL, a0, a1 objc.ID, a2 uintptr) objc.ID {
			defer func() {
				if r := recover(); r != nil {
					platform.FatalFFIPanic(r)
				}
			}()
			return f(self, cmd, a0, a1, a2)
		}
	case func(objc.ID, objc.SEL, objc.ID, objc.ID, objc.ID, objc.Block):
		return func(self objc.ID, cmd objc.SEL, a0, a1, a2 objc.ID, a3 objc.Block) {
			defer func() {
				if r := recover(); r != nil {
					platform.FatalFFIPanic(r)
				}
			}()
			f(self, cmd, a0, a1, a2, a3)
		}
	case func(objc.ID, objc.SEL, objc.ID, objc.ID, objc.ID, uintptr):
		return func(self objc.ID, cmd objc.SEL, a0, a1, a2 objc.ID, a3 uintptr) {
			defer func() {
				if r := recover(); r != nil {
					platform.FatalFFIPanic(r)
				}
			}()
			f(self, cmd, a0, a1, a2, a3)
		}
	case func(objc.ID, objc.SEL, objc.ID, objc.ID, objc.ID, objc.ID) objc.ID:
		return func(self objc.ID, cmd objc.SEL, a0, a1, a2, a3 objc.ID) objc.ID {
			defer func() {
				if r := recover(); r != nil {
					platform.FatalFFIPanic(r)
				}
			}()
			return f(self, cmd, a0, a1, a2, a3)
		}
	case func(objc.ID, objc.SEL, objc.ID, objc.ID, objc.ID, objc.ID, objc.Block):
		return func(self objc.ID, cmd objc.SEL, a0, a1, a2, a3 objc.ID, a4 objc.Block) {
			defer func() {
				if r := recover(); r != nil {
					platform.FatalFFIPanic(r)
				}
			}()
			f(self, cmd, a0, a1, a2, a3, a4)
		}
	default:
		panic(fmt.Sprintf("darwin: unsupported Objective-C method signature %T", fn))
	}
}
