//go:build windows && amd64

#include "textflag.h"

// Win64 ABI tail-jump trampolines for UIA inbound callbacks carrying float64
// arguments in XMM1/XMM2. Each entry targets its own Go callback global so
// runtime.NewCallback never deduplicates distinct vtable slots.

// IRawElementProviderFragmentRoot::ElementProviderFromPoint(this, double x, double y, out)
// Win64: RCX=this, XMM1=x, XMM2=y, R9=out -> (this, xBits, yBits, out)
TEXT ·uiaAMD64ElemFromPt(SB),NOSPLIT|NOFRAME,$0
	MOVQ	X1, DX
	MOVQ	X2, R8
	MOVQ	·uiaCB_ElemFromPt(SB), AX
	JMP	AX

// IRangeValueProvider::SetValue(this, double val)
// Win64: RCX=this, XMM1=val -> (this, valBits)
TEXT ·uiaAMD64RangeSetVal(SB),NOSPLIT|NOFRAME,$0
	MOVQ	X1, DX
	MOVQ	·uiaCB_RangeSetVal(SB), AX
	JMP	AX

// func uiaAMD64ElemFromPtAddr() uintptr
TEXT ·uiaAMD64ElemFromPtAddr(SB),NOSPLIT,$0-8
	MOVQ	$·uiaAMD64ElemFromPt(SB), AX
	MOVQ	AX, ret+0(FP)
	RET

// func uiaAMD64RangeSetValAddr() uintptr
TEXT ·uiaAMD64RangeSetValAddr(SB),NOSPLIT,$0-8
	MOVQ	$·uiaAMD64RangeSetVal(SB), AX
	MOVQ	AX, ret+0(FP)
	RET
