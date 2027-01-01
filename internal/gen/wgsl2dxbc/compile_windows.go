//go:build windows && (amd64 || arm64)

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	d3dCompileOptLevel3 uint32 = 0x8000
	// D3DCOMPILER_STRIP_DEBUG_INFO (1) | REFLECTION_DATA (2) | PRIVATE_DATA (4) | TEST_BLOBS (8)
	d3dStripFlagsAll uint32 = 0xF

	slotIUnknownRelease            uintptr = 2
	slotID3D10BlobGetBufferPointer uintptr = 3
	slotID3D10BlobGetBufferSize    uintptr = 4
)

var (
	d3dcompilerDLL      = windows.NewLazySystemDLL("d3dcompiler_47.dll")
	procD3DCompile      = d3dcompilerDLL.NewProc("D3DCompile")
	procD3DStripShader  = d3dcompilerDLL.NewProc("D3DStripShader")
	procD3DDisassemble  = d3dcompilerDLL.NewProc("D3DDisassemble")
	compilerEntryMainC  = [...]byte{'m', 'a', 'i', 'n', 0}
	compilerTargetVSSM5 = [...]byte{'v', 's', '_', '5', '_', '0', 0}
	compilerTargetPSSM5 = [...]byte{'p', 's', '_', '5', '_', '0', 0}
)

func foreignPtr(addr uintptr) unsafe.Pointer {
	return *(*unsafe.Pointer)(unsafe.Pointer(&addr))
}

func comVtableFn(obj, slot uintptr) uintptr {
	vtable := *(*uintptr)(foreignPtr(obj))
	return *(*uintptr)(unsafe.Add(foreignPtr(vtable), slot*unsafe.Sizeof(uintptr(0))))
}

func comRelease(obj uintptr) {
	if obj == 0 {
		return
	}
	_, _, _ = syscall.SyscallN(comVtableFn(obj, slotIUnknownRelease), obj)
}

func blobBytes(blob uintptr) ([]byte, error) {
	ptr, _, _ := syscall.SyscallN(comVtableFn(blob, slotID3D10BlobGetBufferPointer), blob)
	sz, _, _ := syscall.SyscallN(comVtableFn(blob, slotID3D10BlobGetBufferSize), blob)
	if ptr == 0 || sz == 0 {
		return nil, errors.New("d3dcompiler blob returned empty buffer")
	}
	out := make([]byte, int(sz))
	copy(out, unsafe.Slice((*byte)(foreignPtr(ptr)), int(sz)))
	return out, nil
}

func readFileVersionString(path string) (string, error) {
	var handle windows.Handle
	sz, err := windows.GetFileVersionInfoSize(path, &handle)
	if err != nil || sz == 0 {
		return "", fmt.Errorf("GetFileVersionInfoSize(%s): %w", path, err)
	}
	data := make([]byte, sz)
	if err := windows.GetFileVersionInfo(path, uint32(handle), sz, unsafe.Pointer(&data[0])); err != nil {
		return "", fmt.Errorf("GetFileVersionInfo(%s): %w", path, err)
	}
	var infoPtr *windows.VS_FIXEDFILEINFO
	var infoLen uint32
	if err := windows.VerQueryValue(unsafe.Pointer(&data[0]), `\`, unsafe.Pointer(&infoPtr), &infoLen); err != nil {
		return "", fmt.Errorf("VerQueryValue(%s): %w", path, err)
	}
	if infoPtr == nil || infoLen < uint32(unsafe.Sizeof(windows.VS_FIXEDFILEINFO{})) {
		return "", fmt.Errorf("VerQueryValue(%s): invalid VS_FIXEDFILEINFO length %d", path, infoLen)
	}
	ms := infoPtr.FileVersionMS
	ls := infoPtr.FileVersionLS
	return fmt.Sprintf("%d.%d.%d.%d", ms>>16, ms&0xFFFF, ls>>16, ls&0xFFFF), nil
}

func compilerDLLMetadata() (modPath, ver, sum string, err error) {
	if err := d3dcompilerDLL.Load(); err != nil {
		return "", "", "", err
	}
	buf := make([]uint16, windows.MAX_PATH)
	for {
		n, err := windows.GetModuleFileName(windows.Handle(d3dcompilerDLL.Handle()), &buf[0], uint32(len(buf)))
		if err != nil {
			return "", "", "", err
		}
		if int(n) < len(buf) {
			buf = buf[:n]
			break
		}
		buf = make([]uint16, len(buf)*2)
	}
	modPath = windows.UTF16ToString(buf)
	ver, err = readFileVersionString(modPath)
	if err != nil {
		return "", "", "", err
	}
	absPath, err := filepath.Abs(modPath)
	if err != nil {
		return "", "", "", err
	}
	raw, err := fs.ReadFile(os.DirFS(filepath.Dir(absPath)), filepath.Base(absPath))
	if err != nil {
		return "", "", "", err
	}
	return modPath, ver, sha256Hex(raw), nil
}

func d3dCompile(stage, entry string, hlsl []byte) ([]byte, error) {
	if err := procD3DCompile.Find(); err != nil {
		return nil, err
	}
	if len(hlsl) == 0 {
		return nil, fmt.Errorf("empty HLSL source for %s:%s", stage, entry)
	}
	target := &compilerTargetVSSM5[0]
	if stage == stageFragment {
		target = &compilerTargetPSSM5[0]
	}
	var codeBlob, errBlob uintptr
	r, _, _ := procD3DCompile.Call(
		uintptr(unsafe.Pointer(&hlsl[0])),
		uintptr(len(hlsl)),
		0,
		0,
		0,
		uintptr(unsafe.Pointer(&compilerEntryMainC[0])),
		uintptr(unsafe.Pointer(target)),
		uintptr(d3dCompileOptLevel3),
		0,
		uintptr(unsafe.Pointer(&codeBlob)),
		uintptr(unsafe.Pointer(&errBlob)),
	)
	if errBlob != 0 {
		defer comRelease(errBlob)
	}
	if int32(r) < 0 {
		msg := ""
		if errBlob != 0 {
			if raw, berr := blobBytes(errBlob); berr == nil {
				msg = string(raw)
			}
		}
		return nil, fmt.Errorf("D3DCompile(%s:%s): %w (%#x): %s", stage, entry, syscall.Errno(uint32(r)), uint32(r), msg)
	}
	if errBlob != 0 {
		raw, err := blobBytes(errBlob)
		if err != nil {
			return nil, fmt.Errorf("D3DCompile(%s:%s) diagnostics: %w", stage, entry, err)
		}
		if err := d3dCompileWarningError(stage, entry, raw); err != nil {
			return nil, err
		}
	}
	if codeBlob == 0 {
		return nil, errors.New("D3DCompile returned non-negative HRESULT with NULL blob")
	}
	defer comRelease(codeBlob)
	return blobBytes(codeBlob)
}

func d3dStrip(stage, entry string, unstripped []byte) ([]byte, error) {
	if err := procD3DStripShader.Find(); err != nil {
		return nil, err
	}
	var strippedBlob uintptr
	sr, _, _ := procD3DStripShader.Call(
		uintptr(unsafe.Pointer(&unstripped[0])),
		uintptr(len(unstripped)),
		uintptr(d3dStripFlagsAll),
		uintptr(unsafe.Pointer(&strippedBlob)),
	)
	if int32(sr) < 0 {
		return nil, fmt.Errorf("D3DStripShader(%s:%s): %w (%#x)", stage, entry, syscall.Errno(uint32(sr)), uint32(sr))
	}
	if strippedBlob == 0 {
		return nil, errors.New("D3DStripShader returned non-negative HRESULT with NULL blob")
	}
	defer comRelease(strippedBlob)
	return blobBytes(strippedBlob)
}

func d3dDisassemble(stage, entry string, dxbc []byte) (string, error) {
	if err := procD3DDisassemble.Find(); err != nil {
		return "", err
	}
	var asmBlob uintptr
	r, _, _ := procD3DDisassemble.Call(
		uintptr(unsafe.Pointer(&dxbc[0])),
		uintptr(len(dxbc)),
		0,
		0,
		uintptr(unsafe.Pointer(&asmBlob)),
	)
	if int32(r) < 0 {
		return "", fmt.Errorf("D3DDisassemble(%s:%s): %w (%#x)", stage, entry, syscall.Errno(uint32(r)), uint32(r))
	}
	if asmBlob == 0 {
		return "", errors.New("D3DDisassemble returned non-negative HRESULT with NULL blob")
	}
	defer comRelease(asmBlob)
	raw, err := blobBytes(asmBlob)
	if err != nil {
		return "", err
	}
	// Strip trailing NUL if present.
	raw = bytes.TrimRight(raw, "\x00")
	return string(raw), nil
}

// compileDXBCOnce compiles all 13 HLSL SM 5.0 modules, validates unstripped RDEF
// with Layer 1 reflectName bindings, strips with D3DStripShader(0xF), validates
// stripped chunks/ISGN/OSGN/SHEX + PS ISGN ⊆ VS OSGN, and cross-checks D3DDisassemble.
func compileDXBCOnce(hlslDir, outDir string) error {
	hlslRoot, err := os.OpenRoot(hlslDir)
	if err != nil {
		return err
	}
	defer func() { _ = hlslRoot.Close() }()
	manifestRaw, err := hlslRoot.ReadFile("hlsl_manifest.json")
	if err != nil {
		return fmt.Errorf("read hlsl_manifest.json: %w", err)
	}
	var manifest hlslManifest
	if err := json.Unmarshal(manifestRaw, &manifest); err != nil {
		return fmt.Errorf("decode hlsl_manifest.json: %w", err)
	}
	if len(manifest.Modules) != len(expectedModuleContracts) {
		return fmt.Errorf("hlsl_manifest has %d modules, want %d", len(manifest.Modules), len(expectedModuleContracts))
	}
	if err := os.MkdirAll(outDir, 0o755); err != nil { //nolint:gosec // G703: offline CLI output directory
		return err
	}
	outRoot, err := os.OpenRoot(outDir)
	if err != nil {
		return err
	}
	defer func() { _ = outRoot.Close() }()

	sigs := make(map[string]struct{ isgn, osgn []sigElement }, len(manifest.Modules))
	blobs := make(map[string][]byte, len(manifest.Modules))
	specs := make([]dxbcModuleSpec, 0, len(manifest.Modules))

	for i := range manifest.Modules {
		mod := &manifest.Modules[i]
		key := mod.Stage + ":" + mod.Entry
		contract, ok := expectedModuleContracts[key]
		if !ok {
			return fmt.Errorf("unexpected module %q in hlsl_manifest", key)
		}
		hlsl, err := hlslRoot.ReadFile(mod.File)
		if err != nil {
			return err
		}
		if got := sha256Hex(hlsl); got != mod.SHA256 {
			return fmt.Errorf("%s HLSL SHA-256 mismatch: got %s, manifest %s", key, got, mod.SHA256)
		}
		unstripped, err := d3dCompile(mod.Stage, mod.Entry, hlsl)
		if err != nil {
			return err
		}
		if err := validateManifestBindings(key, contract, mod.Bindings); err != nil {
			return err
		}
		if err := validateUnstrippedRDEF(contract, mod.Bindings, unstripped); err != nil {
			return err
		}
		stripped, err := d3dStrip(mod.Stage, mod.Entry, unstripped)
		if err != nil {
			return err
		}
		isgn, osgn, shexRegs, err := validateStrippedDXBC(contract, stripped)
		if err != nil {
			return err
		}
		asm, err := d3dDisassemble(mod.Stage, mod.Entry, stripped)
		if err != nil {
			return err
		}
		disasmRegs, err := parseDisassemblyRegisters(asm)
		if err != nil {
			return fmt.Errorf("%s D3DDisassemble parse: %w", key, err)
		}
		if !slices.Equal(disasmRegs, shexRegs) {
			return fmt.Errorf("%s D3DDisassemble registers %v != SHEX %v", key, disasmRegs, shexRegs)
		}

		fileName := contract.dxbcFileName()
		if err := outRoot.WriteFile(fileName, stripped, 0o644); err != nil {
			return err
		}
		sigs[key] = struct{ isgn, osgn []sigElement }{isgn: isgn, osgn: osgn}
		blobs[key] = stripped
		specs = append(specs, dxbcModuleSpec{
			Stage:         contract.Stage,
			Entry:         contract.Entry,
			File:          fileName,
			Bytes:         len(stripped),
			SHA256:        sha256Hex(stripped),
			Registers:     slices.Clone(shexRegs),
			AttrCount:     contract.AttrCount,
			DisasmChecked: true,
		})
	}
	if err := validateAllPipelineLinks(sigs); err != nil {
		return err
	}

	dllPath, dllVer, dllSHA, err := compilerDLLMetadata()
	if err != nil {
		return err
	}
	report := dxbcBuildReport{
		SchemaVersion:       1,
		ExpectedWGSLSHA256:  manifest.ExpectedWGSLSHA256,
		ExpectedSPIRVSHA256: manifest.ExpectedSPIRVSHA256,
		ExpectedDXBCSHA256:  canonicalDXBCSHA256(blobs),
		CompilerDLLPath:     dllPath,
		CompilerDLLVersion:  dllVer,
		CompilerDLLSHA256:   dllSHA,
		CompileOptFlags:     d3dCompileOptLevel3,
		StripFlags:          d3dStripFlagsAll,
		Modules:             specs,
	}
	raw, err := json.MarshalIndent(report, "", "  ")
	if err != nil {
		return err
	}
	raw = append(raw, '\n')
	return outRoot.WriteFile("dxbc_build_report.json", raw, 0o644)
}

// compileDXBCWindows runs two independent subprocess invocations of this binary
// with -compile-dxbc-once and verifies all 13 stripped .dxbc files are byte-identical.
func compileDXBCWindows(hlslDir, outDir string) error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	return compileDXBCWithSubprocess(hlslDir, outDir, func(dst string) error {
		cmd := exec.CommandContext(context.Background(), exe, "-compile-dxbc-once", "-hlsl-dir", hlslDir, "-out-dir", dst)
		out, err := cmd.CombinedOutput()
		if err != nil {
			return fmt.Errorf("subprocess compile to %s failed: %w\n%s", dst, err, string(out))
		}
		return nil
	})
}

func compileDXBCWithSubprocess(_, outDir string, runOnce func(dst string) error) error {
	dirA, err := os.MkdirTemp("", "wgsl2dxbc-a-*")
	if err != nil {
		return err
	}
	defer func() { _ = os.RemoveAll(dirA) }()
	dirB, err := os.MkdirTemp("", "wgsl2dxbc-b-*")
	if err != nil {
		return err
	}
	defer func() { _ = os.RemoveAll(dirB) }()

	if err := runOnce(dirA); err != nil {
		return err
	}
	if err := runOnce(dirB); err != nil {
		return err
	}

	reportRaw, err := os.ReadFile(filepath.Join(dirA, "dxbc_build_report.json"))
	if err != nil {
		return err
	}
	var report dxbcBuildReport
	if err := json.Unmarshal(reportRaw, &report); err != nil {
		return err
	}
	if err := os.MkdirAll(outDir, 0o755); err != nil { //nolint:gosec // G703: offline CLI output directory
		return err
	}
	outRoot, err := os.OpenRoot(outDir)
	if err != nil {
		return err
	}
	defer func() { _ = outRoot.Close() }()
	for i := range report.Modules {
		mod := &report.Modules[i]
		bytesA, err := os.ReadFile(filepath.Join(dirA, mod.File))
		if err != nil {
			return err
		}
		bytesB, err := os.ReadFile(filepath.Join(dirB, mod.File))
		if err != nil {
			return err
		}
		if !bytes.Equal(bytesA, bytesB) {
			return fmt.Errorf("non-deterministic DXBC output for %s:%s across independent subprocesses", mod.Stage, mod.Entry)
		}
		mod.Deterministic = true
		if err := outRoot.WriteFile(mod.File, bytesA, 0o644); err != nil {
			return err
		}
	}
	finalRaw, err := json.MarshalIndent(report, "", "  ")
	if err != nil {
		return err
	}
	finalRaw = append(finalRaw, '\n')
	return outRoot.WriteFile("dxbc_build_report.json", finalRaw, 0o644)
}
