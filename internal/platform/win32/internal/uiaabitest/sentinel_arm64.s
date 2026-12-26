//go:build windows && arm64

#include "textflag.h"

// callWithSentinels bridges syscall.SyscallN (R0 = *arm64CallArgs) to an ARM64
// COM vtable target while verifying callee-saved R19..R28 and D8..D15 stay intact.
// R18 (Windows ARM64 TEB) is never read or written.
//
// Stack frame (176 bytes, 16-byte aligned):
//   0..15(RSP)   : caller (R29, R30)
//   16(RSP)      : after (*SentinelState)
//   24(RSP)      : return value (HRESULT)
//   32..111(RSP) : caller R19..R28
//   112..175(RSP): caller F8..F15
TEXT ·callWithSentinels(SB),NOSPLIT|NOFRAME,$0
	SUB	$176, RSP
	STP	(R29, R30), 0(RSP)
	MOVD	RSP, R29
	STP	(R19, R20), 32(RSP)
	STP	(R21, R22), 48(RSP)
	STP	(R23, R24), 64(RSP)
	STP	(R25, R26), 80(RSP)
	STP	(R27, g), 96(RSP)
	FSTPD	(F8, F9), 112(RSP)
	FSTPD	(F10, F11), 128(RSP)
	FSTPD	(F12, F13), 144(RSP)
	FSTPD	(F14, F15), 160(RSP)

	MOVD	R0, R9
	MOVD	72(R9), R10
	MOVD	R10, 16(RSP)
	MOVD	64(R9), R10

	LDP	0(R10), (R19, R20)
	LDP	16(R10), (R21, R22)
	LDP	32(R10), (R23, R24)
	LDP	48(R10), (R25, R26)
	LDP	64(R10), (R27, g)
	FLDPD	80(R10), (F8, F9)
	FLDPD	96(R10), (F10, F11)
	FLDPD	112(R10), (F12, F13)
	FLDPD	128(R10), (F14, F15)

	MOVD	0(R9), R16
	MOVD	8(R9), R0
	MOVD	16(R9), R1
	MOVD	24(R9), R2
	MOVD	32(R9), R3
	MOVD	40(R9), R4
	FLDPD	48(R9), (F0, F1)
	BL	(R16)

	// Capture callee-saved registers immediately with small offsets (no REGTMP).
	MOVD	R0, 24(RSP)
	MOVD	16(RSP), R17
	STP	(R19, R20), 0(R17)
	STP	(R21, R22), 16(R17)
	STP	(R23, R24), 32(R17)
	STP	(R25, R26), 48(R17)
	STP	(R27, g), 64(R17)
	FSTPD	(F8, F9), 80(R17)
	FSTPD	(F10, F11), 96(R17)
	FSTPD	(F12, F13), 112(R17)
	FSTPD	(F14, F15), 128(R17)

	FLDPD	112(RSP), (F8, F9)
	FLDPD	128(RSP), (F10, F11)
	FLDPD	144(RSP), (F12, F13)
	FLDPD	160(RSP), (F14, F15)
	LDP	32(RSP), (R19, R20)
	LDP	48(RSP), (R21, R22)
	LDP	64(RSP), (R23, R24)
	LDP	80(RSP), (R25, R26)
	LDP	96(RSP), (R27, g)
	MOVD	24(RSP), R0
	LDP	0(RSP), (R29, R30)
	ADD	$176, RSP
	RET

// func callWithSentinelsAddr() uintptr
TEXT ·callWithSentinelsAddr(SB),NOSPLIT,$0-8
	MOVD	$·callWithSentinels(SB), R0
	MOVD	R0, ret+0(FP)
	RET
