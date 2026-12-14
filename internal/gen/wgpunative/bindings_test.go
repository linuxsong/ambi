package main

import (
	"strings"
	"testing"
)

func TestSignatureRejectsChangedSyscallABI(t *testing.T) {
	decl := clangDeclaration{Name: "wgpuRenderPassEncoderDraw"}
	decl.Type.QualType = "void (WGPURenderPassEncoder, uint32_t, uint32_t, uint32_t, uint64_t)"
	if _, err := signature(decl, nil); err == nil || !strings.Contains(err.Error(), "SyscallN signature changed") {
		t.Fatalf("signature with a changed draw parameter returned %v", err)
	}
}

func TestSignatureRejectsChangedOverrideType(t *testing.T) {
	decl := clangDeclaration{Name: "wgpuSetLogCallback"}
	decl.Type.QualType = "void (WGPULogCallback, uint32_t)"
	first := clangDeclaration{Kind: "ParmVarDecl", Name: "callback"}
	first.Type.QualType = "WGPULogCallback"
	second := clangDeclaration{Kind: "ParmVarDecl", Name: "userdata"}
	second.Type.QualType = "uint32_t"
	decl.Inner = []clangDeclaration{first, second}
	if _, err := signature(decl, nil); err == nil || !strings.Contains(err.Error(), "userdata") {
		t.Fatalf("signature with a changed userdata parameter returned %v", err)
	}
}
