package main

import (
	"slices"
	"strings"
	"testing"
)

func spvIns(opcode uint32, operands ...uint32) []uint32 {
	wc := uint32(len(operands) + 1)
	out := make([]uint32, 0, wc)
	out = append(out, (wc<<16)|opcode)
	out = append(out, operands...)
	return out
}

func buildTestSPIRV(body ...[]uint32) []uint32 {
	words := []uint32{spvMagicNumber, spvVersion15, 0, 100, 0}
	for _, ins := range body {
		words = append(words, ins...)
	}
	return words
}

func hasDecoration(words []uint32, opcode, target, deco uint32) bool {
	for i := 5; i < len(words); {
		wc := int(words[i] >> 16)
		op := words[i] & 0xffff
		if wc < 1 || i+wc > len(words) {
			return false
		}
		ins := words[i : i+wc]
		if op == opcode {
			switch opcode {
			case spvOpDecorate:
				if wc >= 3 && ins[1] == target && ins[2] == deco {
					return true
				}
			case spvOpMemberDecorate:
				if wc >= 4 && ins[1] == target && ins[3] == deco {
					return true
				}
			}
		}
		i += wc
	}
	return false
}

func TestStripLayoutPreservesExplicitAndStripsImplicit(t *testing.T) {
	const (
		idFloat        uint32 = 1
		idVec4         uint32 = 2
		idUint         uint32 = 3
		idLen4         uint32 = 4
		idNestedArrExp uint32 = 5
		idUniformSt    uint32 = 6
		idBlockWrap    uint32 = 7
		idLocalArr     uint32 = 8
		idLocalSt      uint32 = 9
		idUnrefSt      uint32 = 10
		idPtrUniform   uint32 = 11
		idPtrFuncArr   uint32 = 12
		idPtrFuncSt    uint32 = 13
		idVarUniform   uint32 = 14
		idVarFuncArr   uint32 = 15
		idVarFuncSt    uint32 = 16
		idAccess       uint32 = 19
		idStorageArr   uint32 = 22
		idPtrStorage   uint32 = 23
		idVarStorage   uint32 = 24
		idPtrPhysBuf   uint32 = 25
		idAccessIB     uint32 = 26
		idAccessPtr    uint32 = 27
	)

	const spvDecoLocation uint32 = 30
	const spvOpNop uint32 = 0

	in := buildTestSPIRV(
		spvIns(spvOpDecorate, idNestedArrExp, spvDecoArrayStride, 16),
		spvIns(spvOpDecorate, idStorageArr, spvDecoArrayStride, 16),
		// Explicit-layout pointer ArrayStride (e.g. PhysicalStorageBuffer) must stay.
		spvIns(spvOpDecorate, idPtrPhysBuf, spvDecoArrayStride, 32),
		spvIns(spvOpDecorate, idUniformSt, spvDecoMatrixStride, 16),
		spvIns(spvOpMemberDecorate, idUniformSt, 0, spvDecoOffset, 0),
		spvIns(spvOpMemberDecorate, idUniformSt, 0, spvDecoRowMajor),
		spvIns(spvOpDecorate, idBlockWrap, spvDecoBlock),
		spvIns(spvOpMemberDecorate, idBlockWrap, 0, spvDecoOffset, 0),
		// Non-explicit decorations that must be stripped.
		spvIns(spvOpDecorate, idLocalArr, spvDecoArrayStride, 16),
		spvIns(spvOpDecorate, idLocalSt, spvDecoMatrixStride, 16),
		spvIns(spvOpMemberDecorate, idLocalSt, 0, spvDecoOffset, 0),
		spvIns(spvOpMemberDecorate, idLocalSt, 0, spvDecoMatrixStride, 16),
		spvIns(spvOpMemberDecorate, idLocalSt, 0, spvDecoRowMajor),
		spvIns(spvOpMemberDecorate, idLocalSt, 0, spvDecoColMajor),
		spvIns(spvOpMemberDecorate, idUnrefSt, 0, spvDecoOffset, 0),
		// Non-layout decoration must be preserved.
		spvIns(spvOpDecorate, idVarFuncSt, spvDecoLocation, 0),
		spvIns(spvOpNop),
		// Types and pointers.
		spvIns(spvOpTypeArray, idNestedArrExp, idVec4, idLen4),
		spvIns(spvOpTypeRuntimeArray, idStorageArr, idFloat),
		spvIns(spvOpTypeStruct, idUniformSt, idNestedArrExp),
		spvIns(spvOpTypeStruct, idBlockWrap, idUniformSt),
		spvIns(spvOpTypeArray, idLocalArr, idVec4, idLen4),
		spvIns(spvOpTypeStruct, idLocalSt, idLocalArr),
		spvIns(spvOpTypeStruct, idUnrefSt, idFloat),
		spvIns(spvOpTypePointer, idPtrUniform, spvSCUniform, idBlockWrap),
		spvIns(spvOpTypePointer, idPtrStorage, spvSCStorageBuffer, idStorageArr),
		spvIns(spvOpTypePointer, idPtrPhysBuf, spvSCPhysicalStorageBuffer, idUniformSt),
		spvIns(spvOpTypePointer, idPtrFuncArr, spvSCFunction, idLocalArr),
		spvIns(spvOpTypePointer, idPtrFuncSt, spvSCFunction, idLocalSt),
		// Variable & access-chain pointer-use instructions.
		spvIns(spvOpVariable, idPtrUniform, idVarUniform, spvSCUniform),
		spvIns(spvOpVariable, idPtrStorage, idVarStorage, spvSCStorageBuffer),
		spvIns(spvOpVariable, idPtrFuncArr, idVarFuncArr, spvSCFunction),
		spvIns(spvOpVariable, idPtrFuncSt, idVarFuncSt, spvSCFunction),
		spvIns(spvOpAccessChain, idPtrUniform, idAccess, idVarUniform, idLen4),
		spvIns(spvOpInBoundsAccess, idPtrStorage, idAccessIB, idVarStorage, idLen4),
		spvIns(spvOpPtrAccessChain, idPtrPhysBuf, idAccessPtr, idVarUniform, idUint),
	)

	out, err := stripNonExplicitLayoutDecorations(stageVertex, "vs_test", in)
	if err != nil {
		t.Fatalf("stripNonExplicitLayoutDecorations failed: %v", err)
	}
	if !slices.Equal(out[:5], in[:5]) {
		t.Fatalf("header changed: got %v want %v", out[:5], in[:5])
	}

	// Explicit-layout aggregate and pointer decorations remain intact.
	for _, want := range []struct{ op, target, deco uint32 }{
		{spvOpDecorate, idNestedArrExp, spvDecoArrayStride},
		{spvOpDecorate, idStorageArr, spvDecoArrayStride},
		{spvOpDecorate, idPtrPhysBuf, spvDecoArrayStride},
		{spvOpDecorate, idUniformSt, spvDecoMatrixStride},
		{spvOpMemberDecorate, idUniformSt, spvDecoOffset},
		{spvOpMemberDecorate, idUniformSt, spvDecoRowMajor},
		{spvOpDecorate, idBlockWrap, spvDecoBlock},
		{spvOpMemberDecorate, idBlockWrap, spvDecoOffset},
		{spvOpDecorate, idVarFuncSt, spvDecoLocation},
	} {
		if !hasDecoration(out, want.op, want.target, want.deco) {
			t.Fatalf("expected decoration op=%d target=%d deco=%d to be preserved", want.op, want.target, want.deco)
		}
	}

	// Implicit-layout and unreferenced aggregate decorations are stripped.
	for _, forbid := range []struct{ op, target, deco uint32 }{
		{spvOpDecorate, idLocalArr, spvDecoArrayStride},
		{spvOpDecorate, idLocalSt, spvDecoMatrixStride},
		{spvOpMemberDecorate, idLocalSt, spvDecoOffset},
		{spvOpMemberDecorate, idLocalSt, spvDecoMatrixStride},
		{spvOpMemberDecorate, idLocalSt, spvDecoRowMajor},
		{spvOpMemberDecorate, idLocalSt, spvDecoColMajor},
		{spvOpMemberDecorate, idUnrefSt, spvDecoOffset},
	} {
		if hasDecoration(out, forbid.op, forbid.target, forbid.deco) {
			t.Fatalf("expected decoration op=%d target=%d deco=%d to be stripped", forbid.op, forbid.target, forbid.deco)
		}
	}
}

func TestStripLayoutFailClosedErrors(t *testing.T) {
	cases := []struct {
		name    string
		words   []uint32
		wantErr string
	}{
		{
			name:    "too_short",
			words:   []uint32{spvMagicNumber, spvVersion15, 0, 1},
			wantErr: "too short",
		},
		{
			name:    "bad_magic",
			words:   []uint32{0x12345678, spvVersion15, 0, 1, 0},
			wantErr: "invalid SPIR-V magic",
		},
		{
			name:    "bad_version",
			words:   []uint32{spvMagicNumber, 0x00010300, 0, 1, 0},
			wantErr: "invalid SPIR-V version",
		},
		{
			name:    "zero_bound",
			words:   []uint32{spvMagicNumber, spvVersion15, 0, 0, 0},
			wantErr: "bound must be non-zero",
		},
		{
			name:    "nonzero_reserved",
			words:   []uint32{spvMagicNumber, spvVersion15, 0, 1, 7},
			wantErr: "reserved word must be 0",
		},
		{
			name:    "zero_word_count",
			words:   buildTestSPIRV([]uint32{0}),
			wantErr: "invalid instruction wordCount",
		},
		{
			name:    "truncated_instruction",
			words:   buildTestSPIRV([]uint32{(4 << 16) | spvOpDecorate, 1, spvDecoBlock}),
			wantErr: "invalid instruction wordCount",
		},
		{
			name:    "decoration_group",
			words:   buildTestSPIRV(spvIns(spvOpDecorationGroup, 1)),
			wantErr: "unsupported indirect SPIR-V decoration opcode 73",
		},
		{
			name:    "group_decorate",
			words:   buildTestSPIRV(spvIns(spvOpGroupDecorate, 1, 2)),
			wantErr: "unsupported indirect SPIR-V decoration opcode 74",
		},
		{
			name:    "group_member_decorate",
			words:   buildTestSPIRV(spvIns(spvOpGroupMemberDeco, 1, 2, 0)),
			wantErr: "unsupported indirect SPIR-V decoration opcode 75",
		},
		{
			name:    "decorate_id",
			words:   buildTestSPIRV(spvIns(spvOpDecorateId, 1, 6, 2)),
			wantErr: "unsupported indirect SPIR-V decoration opcode 332",
		},
		{
			name:    "member_decorate_id_ext",
			words:   buildTestSPIRV(spvIns(spvOpMemberDecorateId, 1, 0, 35, 2)),
			wantErr: "unsupported indirect SPIR-V decoration opcode 5127",
		},
		{
			name:    "type_forward_pointer",
			words:   buildTestSPIRV(spvIns(spvOpTypeForwardPointer, 1, spvSCPhysicalStorageBuffer)),
			wantErr: "unsupported OpTypeForwardPointer opcode 39",
		},
		{
			name:    "decorate_short_arity",
			words:   buildTestSPIRV(spvIns(spvOpDecorate, 1)),
			wantErr: "OpDecorate at word 5 must have wordCount>=3",
		},
		{
			name:    "decorate_id_out_of_bounds",
			words:   buildTestSPIRV(spvIns(spvOpDecorate, 100, spvDecoBlock)),
			wantErr: "id 100 out of range",
		},
		{
			name:    "member_decorate_short_arity",
			words:   buildTestSPIRV(spvIns(spvOpMemberDecorate, 1, 0)),
			wantErr: "OpMemberDecorate at word 5 must have wordCount>=4",
		},
		{
			name:    "member_decorate_zero_id",
			words:   buildTestSPIRV(spvIns(spvOpMemberDecorate, 0, 0, spvDecoOffset, 0)),
			wantErr: "id 0 out of range",
		},
		{
			name:    "type_struct_short_arity",
			words:   buildTestSPIRV(spvIns(spvOpTypeStruct)),
			wantErr: "OpTypeStruct at word 5 must have wordCount>=2",
		},
		{
			name:    "type_struct_bad_member_id",
			words:   buildTestSPIRV(spvIns(spvOpTypeStruct, 1, 101)),
			wantErr: "id 101 out of range",
		},
		{
			name:    "type_array_bad_arity",
			words:   buildTestSPIRV(spvIns(spvOpTypeArray, 1, 2)),
			wantErr: "OpTypeArray at word 5 must have wordCount=4",
		},
		{
			name:    "type_array_bad_elem_id",
			words:   buildTestSPIRV(spvIns(spvOpTypeArray, 1, 0, 2)),
			wantErr: "id 0 out of range",
		},
		{
			name:    "type_runtime_array_bad_arity",
			words:   buildTestSPIRV(spvIns(spvOpTypeRuntimeArray, 1, 2, 3)),
			wantErr: "OpTypeRuntimeArray at word 5 must have wordCount=3",
		},
		{
			name:    "type_runtime_array_bad_elem_id",
			words:   buildTestSPIRV(spvIns(spvOpTypeRuntimeArray, 1, 100)),
			wantErr: "id 100 out of range",
		},
		{
			name:    "bad_pointer_word_count",
			words:   buildTestSPIRV(spvIns(spvOpTypePointer, 1, spvSCFunction)),
			wantErr: "OpTypePointer at word 5 must have wordCount=4",
		},
		{
			name:    "pointer_bad_pointee_id",
			words:   buildTestSPIRV(spvIns(spvOpTypePointer, 1, spvSCFunction, 0)),
			wantErr: "id 0 out of range",
		},
		{
			name:    "variable_short_arity",
			words:   buildTestSPIRV(spvIns(spvOpVariable, 1, 2)),
			wantErr: "OpVariable at word 5 must have wordCount>=4",
		},
		{
			name:    "variable_bad_id",
			words:   buildTestSPIRV(spvIns(spvOpVariable, 1, 100, spvSCFunction)),
			wantErr: "id 100 out of range",
		},
		{
			name:    "access_chain_short_arity",
			words:   buildTestSPIRV(spvIns(spvOpAccessChain, 1, 2)),
			wantErr: "access chain opcode 65 at word 5 must have wordCount>=4",
		},
		{
			name:    "access_chain_bad_id",
			words:   buildTestSPIRV(spvIns(spvOpInBoundsAccess, 1, 2, 100)),
			wantErr: "id 100 out of range",
		},
		{
			name: "access_chain_undeclared_pointer",
			words: buildTestSPIRV(
				spvIns(spvOpPtrAccessChain, 77, 2, 3, 4),
			),
			wantErr: "access chain result type 77 is not a declared OpTypePointer",
		},
		{
			name: "unknown_storage_class_deterministic",
			words: buildTestSPIRV(
				spvIns(spvOpTypeStruct, 1),
				spvIns(spvOpTypePointer, 2, 5402, 1), // TaskPayloadWorkgroupEXT
				spvIns(spvOpTypePointer, 3, 5403, 1),
			),
			wantErr: "unsupported SPIR-V storage class 5402",
		},
		{
			name: "variable_undeclared_pointer",
			words: buildTestSPIRV(
				spvIns(spvOpVariable, 99, 10, spvSCFunction),
			),
			wantErr: "is not a declared OpTypePointer",
		},
		{
			name: "variable_storage_class_mismatch",
			words: buildTestSPIRV(
				spvIns(spvOpTypeStruct, 1),
				spvIns(spvOpTypePointer, 2, spvSCUniform, 1),
				spvIns(spvOpVariable, 2, 3, spvSCFunction),
			),
			wantErr: "OpVariable storage class 7 != pointer storage class 2",
		},
		{
			name: "implicit_type_with_block",
			words: buildTestSPIRV(
				spvIns(spvOpDecorate, 1, spvDecoBlock),
				spvIns(spvOpTypeStruct, 1),
				spvIns(spvOpTypePointer, 2, spvSCPrivate, 1),
			),
			wantErr: "carries Block/BufferBlock decoration",
		},
		{
			name: "shared_explicit_and_implicit_aggregate",
			words: buildTestSPIRV(
				spvIns(spvOpTypeStruct, 1), // shared leaf aggregate
				spvIns(spvOpTypeStruct, 2, 1),
				spvIns(spvOpTypeStruct, 3, 1),
				spvIns(spvOpTypePointer, 4, spvSCStorageBuffer, 2),
				spvIns(spvOpTypePointer, 5, spvSCWorkgroup, 3),
			),
			wantErr: "aggregate type 1 is shared between explicit-layout and implicit-layout storage classes",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := stripNonExplicitLayoutDecorations(stageVertex, "vs_bad", tc.words)
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("stripNonExplicitLayoutDecorations(%s) = %v, want substring %q", tc.name, err, tc.wantErr)
			}
		})
	}
}
