//go:build windows && amd64

package uiaabitest

import (
	"math"
	"runtime"
	"syscall"
	"unsafe"
)

const (
	// PoisonDX and PoisonR8 fill GPR integer slots while float arguments live
	// strictly in XMM1/XMM2 so Go cannot accidentally read integer registers.
	PoisonDX uintptr = 0xDEADBEEF11223344
	PoisonR8 uintptr = 0xCAFEBABE55667788
)

type amd64PoisonArgs struct {
	fn       uintptr // 0
	this     uintptr // 8
	xBits    uint64  // 16
	yBits    uint64  // 24
	out      uintptr // 32
	poisonDX uintptr // 40
	poisonR8 uintptr // 48
}

var (
	_ = [1]struct{}{}[unsafe.Offsetof(amd64PoisonArgs{}.fn)-0]
	_ = [1]struct{}{}[unsafe.Offsetof(amd64PoisonArgs{}.this)-8]
	_ = [1]struct{}{}[unsafe.Offsetof(amd64PoisonArgs{}.xBits)-16]
	_ = [1]struct{}{}[unsafe.Offsetof(amd64PoisonArgs{}.yBits)-24]
	_ = [1]struct{}{}[unsafe.Offsetof(amd64PoisonArgs{}.out)-32]
	_ = [1]struct{}{}[unsafe.Offsetof(amd64PoisonArgs{}.poisonDX)-40]
	_ = [1]struct{}{}[unsafe.Offsetof(amd64PoisonArgs{}.poisonR8)-48]
	_ = [1]struct{}{}[unsafe.Sizeof(amd64PoisonArgs{})-56]
)

func callElemFromPtPoisonedAddr() uintptr
func callRangeSetValPoisonedAddr() uintptr

// CallElemFromPtPoisoned invokes IRawElementProviderFragmentRoot::ElementProviderFromPoint
// on g0 with poisoned DX/R8 and float64 arguments loaded solely into XMM1/XMM2.
func CallElemFromPtPoisoned(fn, this uintptr, x, y float64, out *uintptr) uint32 {
	args := &amd64PoisonArgs{
		fn:       fn,
		this:     this,
		xBits:    math.Float64bits(x),
		yBits:    math.Float64bits(y),
		out:      uintptr(unsafe.Pointer(out)),
		poisonDX: PoisonDX,
		poisonR8: PoisonR8,
	}
	var pinner runtime.Pinner
	pinner.Pin(args)
	if out != nil {
		pinner.Pin(out)
	}
	defer pinner.Unpin()

	r, _, _ := syscall.SyscallN(callElemFromPtPoisonedAddr(), uintptr(unsafe.Pointer(args)))
	runtime.KeepAlive(args)
	return uint32(r)
}

// CallRangeSetValPoisoned invokes IRangeValueProvider::SetValue on g0 with
// poisoned DX/R8 and val loaded solely into XMM1.
func CallRangeSetValPoisoned(fn, this uintptr, val float64) uint32 {
	args := &amd64PoisonArgs{
		fn:       fn,
		this:     this,
		xBits:    math.Float64bits(val),
		poisonDX: PoisonDX,
		poisonR8: PoisonR8,
	}
	var pinner runtime.Pinner
	pinner.Pin(args)
	defer pinner.Unpin()

	r, _, _ := syscall.SyscallN(callRangeSetValPoisonedAddr(), uintptr(unsafe.Pointer(args)))
	runtime.KeepAlive(args)
	return uint32(r)
}
