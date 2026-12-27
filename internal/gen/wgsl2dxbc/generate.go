package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

func generateHLSLAssets(ctx context.Context, rootDir string) error {
	bin, err := findSpirvCross()
	if err != nil {
		return err
	}
	rev, binSHA, err := spirvCrossRevisionAndSHA256(ctx, bin)
	if err != nil {
		return err
	}
	repo, err := extractSPVFromRepo(os.DirFS(rootDir))
	if err != nil {
		return err
	}
	outDir := filepath.Join(rootDir, filepath.FromSlash(hlslOutDirRel))
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		return err
	}

	reflectArgs := spirvCrossReflectArgs()
	hlslArgs := spirvCrossHLSLArgs()
	manifest := hlslManifest{
		SchemaVersion:       1,
		ExpectedWGSLSHA256:  repo.wgslSHA256,
		ExpectedSPIRVSHA256: repo.spirvSHA256,
		SpirvCrossRevision:  rev,
		SpirvCrossBinarySHA: binSHA,
		ReflectArgs:         reflectArgs,
		HLSLArgs:            hlslArgs,
		Modules:             make([]hlslModuleSpec, 0, len(repo.modules)),
	}

	for _, m := range repo.modules {
		contract := expectedModuleContracts[m.canonicalKey()]
		rawSPV := wordsToLittleEndianBytes(m.Words)

		// Two strictly independent spirv-cross invocations (--reflect and --hlsl are mutually exclusive).
		reflectRaw, err := runSpirvCross(ctx, bin, rawSPV, reflectArgs)
		if err != nil {
			return fmt.Errorf("%s --reflect: %w", m.canonicalKey(), err)
		}
		bindings, err := validateLayer1Reflection(contract, reflectRaw)
		if err != nil {
			return err
		}

		hlslRaw, err := runSpirvCross(ctx, bin, rawSPV, hlslArgs)
		if err != nil {
			return fmt.Errorf("%s --hlsl: %w", m.canonicalKey(), err)
		}
		if len(hlslRaw) == 0 {
			return fmt.Errorf("%s: spirv-cross produced empty HLSL", m.canonicalKey())
		}
		if err := validateHLSLSM50(contract, hlslRaw); err != nil {
			return err
		}
		fileName := contract.hlslFileName()
		if err := os.WriteFile(filepath.Join(outDir, fileName), hlslRaw, 0o644); err != nil {
			return err
		}
		manifest.Modules = append(manifest.Modules, hlslModuleSpec{
			Stage:      contract.Stage,
			Entry:      contract.Entry,
			File:       fileName,
			SHA256:     sha256Hex(hlslRaw),
			Registers:  contract.expectedRegisters(),
			AttrCount:  contract.AttrCount,
			Bindings:   bindings,
			ReflectRaw: sha256Hex(reflectRaw),
		})
	}
	raw, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		return err
	}
	raw = append(raw, '\n')
	return os.WriteFile(filepath.Join(rootDir, filepath.FromSlash(hlslManifestRel)), raw, 0o644)
}

func generateGoAssetsFromDXBC(rootDir, dxbcDir string) error {
	reportRaw, err := os.ReadFile(filepath.Join(dxbcDir, "dxbc_build_report.json"))
	if err != nil {
		return fmt.Errorf("read dxbc_build_report.json: %w", err)
	}
	var report dxbcBuildReport
	if err := json.Unmarshal(reportRaw, &report); err != nil {
		return fmt.Errorf("decode dxbc_build_report.json: %w", err)
	}
	if report.SchemaVersion != 1 {
		return fmt.Errorf("dxbc_build_report schema_version=%d, want 1", report.SchemaVersion)
	}
	if report.CompileOptFlags != 0x8000 {
		return fmt.Errorf("dxbc_build_report compile_opt_flags=%#x, want 0x8000", report.CompileOptFlags)
	}
	if report.CompilerDLLPath == "" || report.CompilerDLLVersion == "" || !isLowerHex64(report.CompilerDLLSHA256) {
		return errors.New("dxbc_build_report missing or invalid compiler DLL metadata")
	}
	if report.StripFlags != 0xF {
		return fmt.Errorf("dxbc_build_report strip_flags=%#x, want 0xF", report.StripFlags)
	}
	if len(report.Modules) != len(expectedModuleContracts) {
		return fmt.Errorf("dxbc_build_report has %d modules, want %d", len(report.Modules), len(expectedModuleContracts))
	}

	hlslRaw, err := os.ReadFile(filepath.Join(rootDir, filepath.FromSlash(hlslManifestRel)))
	if err != nil {
		return err
	}
	var hManifest hlslManifest
	if err := json.Unmarshal(hlslRaw, &hManifest); err != nil {
		return err
	}
	if report.ExpectedWGSLSHA256 != hManifest.ExpectedWGSLSHA256 || report.ExpectedSPIRVSHA256 != hManifest.ExpectedSPIRVSHA256 {
		return errors.New("dxbc_build_report digests do not match hlsl_manifest.json")
	}

	outDXBCDir := filepath.Join(rootDir, filepath.FromSlash(dxbcOutDirRel))
	if err := os.MkdirAll(outDXBCDir, 0o755); err != nil {
		return err
	}
	outRoot, err := os.OpenRoot(outDXBCDir)
	if err != nil {
		return err
	}
	defer func() { _ = outRoot.Close() }()

	blobs := make(map[string][]byte, len(report.Modules))
	sigs := make(map[string]struct{ isgn, osgn []sigElement }, len(report.Modules))
	for i := range report.Modules {
		mod := &report.Modules[i]
		key := mod.Stage + ":" + mod.Entry
		contract, ok := expectedModuleContracts[key]
		if !ok {
			return fmt.Errorf("unexpected DXBC module %q", key)
		}
		if !mod.Deterministic || !mod.DisasmChecked {
			return fmt.Errorf("%s must have deterministic=true and disasm_checked=true", key)
		}
		data, err := os.ReadFile(filepath.Join(dxbcDir, mod.File))
		if err != nil {
			return err
		}
		if got := sha256Hex(data); got != mod.SHA256 {
			return fmt.Errorf("%s DXBC SHA-256 mismatch: got %s, report %s", key, got, mod.SHA256)
		}
		isgn, osgn, regs, err := validateStrippedDXBC(contract, data)
		if err != nil {
			return err
		}
		if !slices.Equal(regs, mod.Registers) {
			return fmt.Errorf("%s SHEX registers %v != report %v", key, regs, mod.Registers)
		}
		if err := outRoot.WriteFile(contract.dxbcFileName(), data, 0o644); err != nil {
			return err
		}
		blobs[key] = data
		sigs[key] = struct{ isgn, osgn []sigElement }{isgn: isgn, osgn: osgn}
	}
	if err := validateAllPipelineLinks(sigs); err != nil {
		return err
	}
	if got := canonicalDXBCSHA256(blobs); got != report.ExpectedDXBCSHA256 {
		return fmt.Errorf("canonical DXBC SHA-256 mismatch: got %s, report %s", got, report.ExpectedDXBCSHA256)
	}

	manifestOut, err := json.MarshalIndent(report, "", "  ")
	if err != nil {
		return err
	}
	manifestOut = append(manifestOut, '\n')
	if err := os.WriteFile(filepath.Join(rootDir, filepath.FromSlash(dxbcManifestRel)), manifestOut, 0o644); err != nil {
		return err
	}
	if err := writeDigestGoFile(rootDir, &report); err != nil {
		return err
	}
	return writeEmbedGoFile(rootDir)
}

func writeDigestGoFile(rootDir string, report *dxbcBuildReport) error {
	var b strings.Builder
	b.WriteString("// Code generated by internal/gen/wgsl2dxbc; DO NOT EDIT.\n\n")
	b.WriteString("package d3d11native\n\n")
	b.WriteString("const (\n")
	fmt.Fprintf(&b, "\t// ExpectedWGSLSHA256 is the exact SHA-256 digest of internal/gpu's WGSL shaderSource.\n")
	fmt.Fprintf(&b, "\tExpectedWGSLSHA256 = %q\n\n", report.ExpectedWGSLSHA256)
	fmt.Fprintf(&b, "\t// ExpectedSPIRVSHA256 is the canonical SHA-256 digest of the shared 13 SPIR-V modules.\n")
	fmt.Fprintf(&b, "\tExpectedSPIRVSHA256 = %q\n\n", report.ExpectedSPIRVSHA256)
	fmt.Fprintf(&b, "\t// ExpectedDXBCSHA256 is the canonical SHA-256 digest across all 13 stripped SM 5.0 DXBC modules.\n")
	fmt.Fprintf(&b, "\tExpectedDXBCSHA256 = %q\n\n", report.ExpectedDXBCSHA256)
	fmt.Fprintf(&b, "\t// ShaderCompilerVersion records the d3dcompiler_47.dll file version used offline.\n")
	fmt.Fprintf(&b, "\tShaderCompilerVersion = %q\n\n", report.CompilerDLLVersion)
	fmt.Fprintf(&b, "\t// ShaderCompilerSHA256 records the d3dcompiler_47.dll SHA-256 used offline.\n")
	fmt.Fprintf(&b, "\tShaderCompilerSHA256 = %q\n", report.CompilerDLLSHA256)
	b.WriteString(")\n")
	return os.WriteFile(filepath.Join(rootDir, filepath.FromSlash(dxbcDigestGenRel)), []byte(b.String()), 0o644)
}

func writeEmbedGoFile(rootDir string) error {
	var b strings.Builder
	b.WriteString("// Code generated by internal/gen/wgsl2dxbc; DO NOT EDIT.\n\n")
	b.WriteString("//go:build windows && (amd64 || arm64)\n\n")
	b.WriteString("package d3d11native\n\n")
	b.WriteString("import (\n\t\"embed\"\n\t\"io/fs\"\n)\n\n")
	b.WriteString("//go:embed dxbc/*.dxbc\n")
	b.WriteString("var embeddedDXBCFS embed.FS\n\n")
	b.WriteString("type dxbcShaderEntry struct {\n")
	b.WriteString("\tstage     string\n\tentry     string\n\tfile      string\n\tattrCount int\n}\n\n")
	b.WriteString("var precompiledDXBCModules = []dxbcShaderEntry{\n")
	for _, c := range sortedModuleContracts() {
		fmt.Fprintf(&b, "\t{stage: %q, entry: %q, file: %q, attrCount: %d},\n",
			c.Stage, c.Entry, "dxbc/"+c.dxbcFileName(), c.AttrCount)
	}
	b.WriteString("}\n\n")
	b.WriteString("func loadEmbeddedDXBC(stage, entry string) ([]byte, int, bool) {\n")
	b.WriteString("\tfor i := range precompiledDXBCModules {\n")
	b.WriteString("\t\tm := &precompiledDXBCModules[i]\n")
	b.WriteString("\t\tif m.stage != stage || m.entry != entry {\n\t\t\tcontinue\n\t\t}\n")
	b.WriteString("\t\tdata, err := fs.ReadFile(embeddedDXBCFS, m.file)\n")
	b.WriteString("\t\tif err != nil {\n\t\t\treturn nil, 0, false\n\t\t}\n")
	b.WriteString("\t\treturn data, m.attrCount, true\n")
	b.WriteString("\t}\n\treturn nil, 0, false\n}\n")
	return os.WriteFile(filepath.Join(rootDir, filepath.FromSlash(dxbcEmbedGenRel)), []byte(b.String()), 0o644)
}

// checkDXBCSync is Layer 3: pure Go cross-platform verification requiring zero
// external tools, zero VM, and zero d3dcompiler_47.dll.
func checkDXBCSync(fsys fs.FS) error {
	repo, err := extractSPVFromRepo(fsys)
	if err != nil {
		return err
	}
	wgslSHA, spirvSHA := repo.wgslSHA256, repo.spirvSHA256
	digestSrc, err := fs.ReadFile(fsys, dxbcDigestGenRel)
	if err != nil {
		return fmt.Errorf("read %s: %w", dxbcDigestGenRel, err)
	}
	dWGSL, dSPV, dDXBC, compVer, compSHA, err := parseD3D11DigestGoFile(digestSrc, dxbcDigestGenRel)
	if err != nil {
		return err
	}
	if dWGSL != wgslSHA {
		return fmt.Errorf("WGSL digest mismatch: d3d11native=%s, repo=%s", dWGSL, wgslSHA)
	}
	if dSPV != spirvSHA {
		return fmt.Errorf("SPIR-V digest mismatch: d3d11native=%s, repo=%s", dSPV, spirvSHA)
	}

	hManifest, err := checkHLSLManifestSync(fsys, wgslSHA, spirvSHA)
	if err != nil {
		return err
	}
	dManifest, err := readDXBCManifest(fsys, wgslSHA, spirvSHA, dDXBC, compVer, compSHA)
	if err != nil {
		return err
	}
	if len(hManifest.Modules) != len(expectedModuleContracts) {
		return fmt.Errorf("hlsl_manifest module count=%d, want %d", len(hManifest.Modules), len(expectedModuleContracts))
	}
	return checkAllStrippedDXBCModules(fsys, dManifest)
}

func isLowerHex64(s string) bool {
	if len(s) != 64 {
		return false
	}
	for i := range len(s) {
		c := s[i]
		isDigit := c >= '0' && c <= '9'
		isHex := c >= 'a' && c <= 'f'
		if !isDigit && !isHex {
			return false
		}
	}
	return true
}

func validateManifestBindings(key string, contract moduleContract, got []reflectedBinding) error {
	if len(got) != len(contract.Resources) {
		return fmt.Errorf("HLSL %s bindings len=%d, want %d", key, len(got), len(contract.Resources))
	}
	expByReg := make(map[string]expectedResource, len(contract.Resources))
	for _, r := range contract.Resources {
		expByReg[r.Register] = r
	}
	seenReg := make(map[string]bool, len(got))
	seenName := make(map[string]bool, len(got))
	for _, b := range got {
		if b.ReflectName == "" || seenName[b.ReflectName] {
			return fmt.Errorf("HLSL %s invalid or duplicate reflect_name %q", key, b.ReflectName)
		}
		if seenReg[b.Register] {
			return fmt.Errorf("HLSL %s duplicate binding register %q", key, b.Register)
		}
		exp, ok := expByReg[b.Register]
		if !ok {
			return fmt.Errorf("HLSL %s unexpected binding register %q", key, b.Register)
		}
		if b.Set != exp.Set || b.Binding != exp.Binding || b.Role != exp.Role || b.Kind != exp.Kind || b.BindPoint != exp.BindPoint || b.MinCBBytes != exp.MinCBBytes {
			return fmt.Errorf("HLSL %s binding %q metadata mismatch: got %+v, want %+v", key, b.Register, b, exp)
		}
		seenName[b.ReflectName] = true
		seenReg[b.Register] = true
	}
	return nil
}

func checkHLSLManifestSync(fsys fs.FS, wgslSHA, spirvSHA string) (*hlslManifest, error) {
	raw, err := fs.ReadFile(fsys, hlslManifestRel)
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", hlslManifestRel, err)
	}
	var m hlslManifest
	if err := json.Unmarshal(raw, &m); err != nil {
		return nil, fmt.Errorf("decode %s: %w", hlslManifestRel, err)
	}
	if m.SchemaVersion != 1 {
		return nil, fmt.Errorf("hlsl_manifest.json schema_version=%d, want 1", m.SchemaVersion)
	}
	if m.SpirvCrossRevision == "" {
		return nil, errors.New("hlsl_manifest.json missing spirv_cross_revision")
	}
	if !isLowerHex64(m.SpirvCrossBinarySHA) {
		return nil, errors.New("hlsl_manifest.json invalid spirv_cross_binary_sha256")
	}
	if m.ExpectedWGSLSHA256 != wgslSHA || m.ExpectedSPIRVSHA256 != spirvSHA {
		return nil, errors.New("hlsl_manifest.json digests do not match repo WGSL/SPIR-V")
	}
	if !slices.Equal(m.ReflectArgs, spirvCrossReflectArgs()) || !slices.Equal(m.HLSLArgs, spirvCrossHLSLArgs()) {
		return nil, errors.New("hlsl_manifest.json spirv-cross args mismatch")
	}
	if len(m.Modules) != len(expectedModuleContracts) {
		return nil, fmt.Errorf("hlsl_manifest.json module count=%d, want %d", len(m.Modules), len(expectedModuleContracts))
	}
	seen := make(map[string]bool, len(m.Modules))
	for i := range m.Modules {
		if err := checkHLSLModuleSpec(fsys, &m.Modules[i], seen); err != nil {
			return nil, err
		}
	}
	return &m, nil
}

func checkHLSLModuleSpec(fsys fs.FS, mod *hlslModuleSpec, seen map[string]bool) error {
	key := mod.Stage + ":" + mod.Entry
	contract, ok := expectedModuleContracts[key]
	if !ok {
		return fmt.Errorf("unexpected module %q in hlsl_manifest", key)
	}
	if seen[key] {
		return fmt.Errorf("duplicate module %q in hlsl_manifest", key)
	}
	seen[key] = true
	if mod.File != contract.hlslFileName() {
		return fmt.Errorf("HLSL %s file=%q, want %q", key, mod.File, contract.hlslFileName())
	}
	if mod.AttrCount != contract.AttrCount {
		return fmt.Errorf("HLSL %s attr_count=%d, want %d", key, mod.AttrCount, contract.AttrCount)
	}
	if !slices.Equal(mod.Registers, contract.expectedRegisters()) {
		return fmt.Errorf("HLSL %s registers %v != contract %v", key, mod.Registers, contract.expectedRegisters())
	}
	if !isLowerHex64(mod.ReflectRaw) {
		return fmt.Errorf("HLSL %s invalid reflect_sha256 %q", key, mod.ReflectRaw)
	}
	data, err := fs.ReadFile(fsys, hlslOutDirRel+"/"+mod.File)
	if err != nil {
		return fmt.Errorf("read HLSL %s: %w", mod.File, err)
	}
	if got := sha256Hex(data); got != mod.SHA256 {
		return fmt.Errorf("HLSL %s SHA-256 mismatch: got %s, manifest %s", key, got, mod.SHA256)
	}
	if err := validateHLSLSM50(contract, data); err != nil {
		return err
	}
	return validateManifestBindings(key, contract, mod.Bindings)
}

func readDXBCManifest(fsys fs.FS, wgslSHA, spirvSHA, dxbcSHA, compVer, compSHA string) (*dxbcBuildReport, error) {
	raw, err := fs.ReadFile(fsys, dxbcManifestRel)
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", dxbcManifestRel, err)
	}
	var r dxbcBuildReport
	if err := json.Unmarshal(raw, &r); err != nil {
		return nil, fmt.Errorf("decode %s: %w", dxbcManifestRel, err)
	}
	if r.SchemaVersion != 1 {
		return nil, fmt.Errorf("dxbc_manifest.json schema_version=%d, want 1", r.SchemaVersion)
	}
	if r.CompileOptFlags != 0x8000 {
		return nil, fmt.Errorf("dxbc_manifest.json compile_opt_flags=%#x, want 0x8000", r.CompileOptFlags)
	}
	if r.CompilerDLLPath == "" || r.CompilerDLLVersion == "" || !isLowerHex64(r.CompilerDLLSHA256) {
		return nil, errors.New("dxbc_manifest.json missing or invalid compiler DLL metadata")
	}
	if r.ExpectedWGSLSHA256 != wgslSHA || r.ExpectedSPIRVSHA256 != spirvSHA || r.ExpectedDXBCSHA256 != dxbcSHA {
		return nil, errors.New("dxbc_manifest.json digests do not match repo/d3d11native constants")
	}
	if r.CompilerDLLVersion != compVer || r.CompilerDLLSHA256 != compSHA {
		return nil, errors.New("dxbc_manifest.json compiler metadata does not match d3d11native constants")
	}
	if r.StripFlags != 0xF {
		return nil, fmt.Errorf("dxbc_manifest.json strip_flags=%#x, want 0xF", r.StripFlags)
	}
	return &r, nil
}

func checkAllStrippedDXBCModules(fsys fs.FS, report *dxbcBuildReport) error {
	if len(report.Modules) != len(expectedModuleContracts) {
		return fmt.Errorf("dxbc_manifest has %d modules, want %d", len(report.Modules), len(expectedModuleContracts))
	}
	blobs := make(map[string][]byte, len(report.Modules))
	sigs := make(map[string]struct{ isgn, osgn []sigElement }, len(report.Modules))
	for _, mod := range report.Modules {
		key := mod.Stage + ":" + mod.Entry
		contract, ok := expectedModuleContracts[key]
		if !ok {
			return fmt.Errorf("unexpected module %q in dxbc_manifest", key)
		}
		if _, dup := blobs[key]; dup {
			return fmt.Errorf("duplicate module %q in dxbc_manifest", key)
		}
		if mod.File != contract.dxbcFileName() {
			return fmt.Errorf("%s file=%q, want %q", key, mod.File, contract.dxbcFileName())
		}
		if mod.AttrCount != contract.AttrCount {
			return fmt.Errorf("%s attr_count=%d, want %d", key, mod.AttrCount, contract.AttrCount)
		}
		if !mod.Deterministic || !mod.DisasmChecked {
			return fmt.Errorf("%s missing deterministic/disasm verification flag", key)
		}
		data, err := fs.ReadFile(fsys, dxbcOutDirRel+"/"+mod.File)
		if err != nil {
			return fmt.Errorf("read %s: %w", mod.File, err)
		}
		if mod.Bytes != len(data) {
			return fmt.Errorf("%s bytes=%d, actual %d", key, mod.Bytes, len(data))
		}
		if got := sha256Hex(data); got != mod.SHA256 {
			return fmt.Errorf("%s DXBC SHA-256 mismatch: got %s, manifest %s", key, got, mod.SHA256)
		}
		isgn, osgn, regs, err := validateStrippedDXBC(contract, data)
		if err != nil {
			return err
		}
		if !slices.Equal(regs, mod.Registers) {
			return fmt.Errorf("%s SHEX registers %v != manifest %v", key, regs, mod.Registers)
		}
		blobs[key] = bytes.Clone(data)
		sigs[key] = struct{ isgn, osgn []sigElement }{isgn: isgn, osgn: osgn}
	}
	if err := validateAllPipelineLinks(sigs); err != nil {
		return err
	}
	if got := canonicalDXBCSHA256(blobs); got != report.ExpectedDXBCSHA256 {
		return fmt.Errorf("canonical DXBC SHA-256 mismatch: got %s, manifest %s", got, report.ExpectedDXBCSHA256)
	}
	return nil
}

func findRepoRoot() (string, error) {
	dir, err := os.Getwd()
	if err != nil {
		return "", err
	}
	for {
		if _, statErr := os.Stat(filepath.Join(dir, "go.mod")); statErr == nil {
			return dir, nil
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return "", errors.New("could not locate repository root containing go.mod")
		}
		dir = parent
	}
}
