//go:build windows && arm64

#include "textflag.h"

// dmZoomToRectCall bridges syscall.SyscallN (all arguments in X0..X6 on g0)
// to IDirectManipulationViewport::ZoomToRect(this, left, top, right, bottom, animate)
// using Windows ARM64 AAPCS64 register rules:
//   X0 = this (vp), S0..S3 = left..bottom, X1 = animate.
// Incoming from syscall.SyscallN:
//   R0 = target COM vtable method address
//   R1 = this (vp)
//   R2..R5 = IEEE-754 float32 bit patterns for left, top, right, bottom
//   R6 = animate (BOOL)
TEXT ·dmZoomToRectCall(SB),NOSPLIT|NOFRAME,$0
	STP.W	(R29, R30), -16(RSP)
	MOVD	RSP, R29
	MOVD	R0, R16
	MOVD	R1, R0
	MOVD	R6, R1
	FMOVS	R2, F0
	FMOVS	R3, F1
	FMOVS	R4, F2
	FMOVS	R5, F3
	BL	(R16)
	LDP.P	16(RSP), (R29, R30)
	RET

// func dmZoomToRectAddr() uintptr
TEXT ·dmZoomToRectAddr(SB),NOSPLIT,$0-8
	MOVD	$·dmZoomToRectCall(SB), R0
	MOVD	R0, ret+0(FP)
	RET
