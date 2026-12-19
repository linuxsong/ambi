//go:build windows && dwrite_probe && arm64

#include "textflag.h"

// dwriteCreateAnalysisCall bridges syscall.SyscallN (single pointer in R0 on g0)
// to IDWriteFactory2::CreateGlyphRunAnalysis using Windows ARM64 AAPCS64 rules:
//   X0 = this, X1 = glyphRun, X2 = transform,
//   X3 = renderingMode, X4 = measuringMode, X5 = gridFitMode, X6 = antialiasMode,
//   S0 = baselineOriginX, S1 = baselineOriginY,
//   X7 = glyphRunAnalysis.
// Incoming from syscall.SyscallN:
//   R0 = *dwriteCreateAnalysisArgs
TEXT ·dwriteCreateAnalysisCall(SB),NOSPLIT|NOFRAME,$0
	STP.W	(R29, R30), -16(RSP)
	MOVD	RSP, R29
	MOVD	R0, R9
	MOVD	0(R9), R16
	MOVD	8(R9), R0
	MOVD	16(R9), R1
	MOVD	24(R9), R2
	MOVD	32(R9), R3
	MOVD	40(R9), R4
	MOVD	48(R9), R5
	MOVD	56(R9), R6
	FMOVS	64(R9), F0
	FMOVS	68(R9), F1
	MOVD	72(R9), R7
	BL	(R16)
	LDP.P	16(RSP), (R29, R30)
	RET

// func dwriteCreateAnalysisAddr() uintptr
TEXT ·dwriteCreateAnalysisAddr(SB),NOSPLIT,$0-8
	MOVD	$·dwriteCreateAnalysisCall(SB), R0
	MOVD	R0, ret+0(FP)
	RET
