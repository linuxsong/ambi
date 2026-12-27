//go:build windows && (amd64 || arm64)

package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func TestHelperDXBCCompileOnce(t *testing.T) {
	hlslDir := os.Getenv("AMBI_DXBC_HELPER_HLSL")
	outDir := os.Getenv("AMBI_DXBC_HELPER_OUT")
	if hlslDir == "" || outDir == "" {
		return
	}
	if err := compileDXBCOnce(hlslDir, outDir); err != nil {
		t.Fatalf("compileDXBCOnce failed: %v", err)
	}
}

func TestCompileDXBCWindowsDeterministicAndDisasmVerified(t *testing.T) {
	hlslDir := filepath.Join("testdata", "hlsl_sm50")
	tmpHLSL := t.TempDir()
	manifestSrc := filepath.Join("testdata", "hlsl_manifest.json")
	manifestRaw, err := os.ReadFile(manifestSrc)
	if err != nil {
		t.Fatalf("read %s: %v", manifestSrc, err)
	}
	if err := os.WriteFile(filepath.Join(tmpHLSL, "hlsl_manifest.json"), manifestRaw, 0o644); err != nil {
		t.Fatalf("write manifest: %v", err)
	}
	var m hlslManifest
	if err := json.Unmarshal(manifestRaw, &m); err != nil {
		t.Fatalf("decode manifest: %v", err)
	}
	for _, mod := range m.Modules {
		src, err := os.ReadFile(filepath.Join(hlslDir, mod.File))
		if err != nil {
			t.Fatalf("read %s: %v", mod.File, err)
		}
		if err := os.WriteFile(filepath.Join(tmpHLSL, mod.File), src, 0o644); err != nil {
			t.Fatalf("write %s: %v", mod.File, err)
		}
	}

	outDir := filepath.Join(t.TempDir(), "dxbc")
	if artDir := os.Getenv("AMBI_VM_ARTIFACTS"); artDir != "" {
		outDir = filepath.Join(artDir, "dxbc")
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatalf("os.Executable: %v", err)
	}
	err = compileDXBCWithSubprocess(tmpHLSL, outDir, func(dst string) error {
		cmd := exec.CommandContext(context.Background(), exe, "-test.run=^TestHelperDXBCCompileOnce$")
		cmd.Env = append(os.Environ(),
			"AMBI_DXBC_HELPER_HLSL="+tmpHLSL,
			"AMBI_DXBC_HELPER_OUT="+dst,
		)
		out, runErr := cmd.CombinedOutput()
		if runErr != nil {
			return fmt.Errorf("subprocess compile to %s failed: %w\n%s", dst, runErr, string(out))
		}
		return nil
	})
	if err != nil {
		t.Fatalf("compileDXBCWithSubprocess failed: %v", err)
	}
	reportRaw, err := os.ReadFile(filepath.Join(outDir, "dxbc_build_report.json"))
	if err != nil {
		t.Fatalf("read report: %v", err)
	}
	var rep dxbcBuildReport
	if err := json.Unmarshal(reportRaw, &rep); err != nil {
		t.Fatalf("decode report: %v", err)
	}
	if len(rep.Modules) != len(expectedModuleContracts) {
		t.Fatalf("compiled %d modules, want %d", len(rep.Modules), len(expectedModuleContracts))
	}
	t.Logf("d3dcompiler_47.dll=%s version=%s sha256=%s dxbc_sha256=%s",
		rep.CompilerDLLPath, rep.CompilerDLLVersion, rep.CompilerDLLSHA256, rep.ExpectedDXBCSHA256)
}
