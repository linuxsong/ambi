//go:build windows && amd64

#include "textflag.h"

// Incoming from syscall.SyscallN on g0: CX = *amd64PoisonArgs, RSP % 16 == 8.
// PUSHQ R12 aligns RSP to 16 bytes; SUBQ $32 allocates the Win64 shadow space.
TEXT ·callElemFromPtPoisoned(SB),NOSPLIT|NOFRAME,$0
	PUSHQ	R12
	SUBQ	$32, SP
	MOVQ	CX, R12
	MOVQ	0(R12), AX
	MOVQ	8(R12), CX
	MOVQ	16(R12), X1
	MOVQ	24(R12), X2
	MOVQ	32(R12), R9
	MOVQ	40(R12), DX
	MOVQ	48(R12), R8
	CALL	AX
	ADDQ	$32, SP
	POPQ	R12
	RET

TEXT ·callRangeSetValPoisoned(SB),NOSPLIT|NOFRAME,$0
	PUSHQ	R12
	SUBQ	$32, SP
	MOVQ	CX, R12
	MOVQ	0(R12), AX
	MOVQ	8(R12), CX
	MOVQ	16(R12), X1
	MOVQ	40(R12), DX
	MOVQ	48(R12), R8
	CALL	AX
	ADDQ	$32, SP
	POPQ	R12
	RET

// func callElemFromPtPoisonedAddr() uintptr
TEXT ·callElemFromPtPoisonedAddr(SB),NOSPLIT,$0-8
	MOVQ	$·callElemFromPtPoisoned(SB), AX
	MOVQ	AX, ret+0(FP)
	RET

// func callRangeSetValPoisonedAddr() uintptr
TEXT ·callRangeSetValPoisonedAddr(SB),NOSPLIT,$0-8
	MOVQ	$·callRangeSetValPoisoned(SB), AX
	MOVQ	AX, ret+0(FP)
	RET
