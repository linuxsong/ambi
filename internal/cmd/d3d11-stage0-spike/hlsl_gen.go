package main

import (
	"bytes"
	"cmp"
	"context"
	"crypto/sha256"
	"embed"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"go/ast"
	goparser "go/parser"
	gotoken "go/token"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
)

const (
	spvDigestFileRel = "internal/gpu/vulkannative/shader_digest_gen.go"
	spvSourceFileRel = "internal/gpu/vulkannative/shaders_spv_linux_gen.go"
	spvDigestPrefix  = "ambi-spv-v1\n"

	hlslOutDirRel   = "internal/cmd/d3d11-stage0-spike/testdata/hlsl_sm50"
	hlslManifestRel = "internal/cmd/d3d11-stage0-spike/testdata/hlsl_manifest.json"

	embedHLSLDir  = "testdata/hlsl_sm50"
	embedManifest = "testdata/hlsl_manifest.json"

	stageVertex   = "vertex"
	stageFragment = "fragment"
)

//go:embed testdata/hlsl_sm50/*.hlsl testdata/hlsl_manifest.json
var embeddedHLSLFS embed.FS

var (
	reRegisterSpace = regexp.MustCompile(`(?i)\bregister\s*\([^)]*\bspace\s*[0-9]+`)
	reSamplerArray  = regexp.MustCompile(`(?i)\bSamplerState\s+\w+\s*\[`)
	reRegisterBind  = regexp.MustCompile(`(?i)\bregister\s*\(\s*([btus][0-9]+)\s*\)`)
	reMainEntry     = regexp.MustCompile(`\bmain\s*\(`)
	reCrossInput    = regexp.MustCompile(`(?s)struct\s+SPIRV_Cross_Input\s*\{([^}]*)\}`)
	reTexCoordSem   = regexp.MustCompile(`\bTEXCOORD([0-9]+)\b`)
	reLeadingIdent  = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*`)
)

type spvModule struct {
	Stage string
	Entry string
	Words []uint32
}

func (m spvModule) canonicalKey() string {
	return m.Stage + ":" + m.Entry
}

func (m spvModule) hlslFileName() string {
	return m.Stage + "_" + m.Entry + ".hlsl"
}

type extractedSPVRepo struct {
	wgslSHA256  string
	spirvSHA256 string
	modules     []spvModule
}

type hlslModuleSpec struct {
	Stage     string `json:"stage"`
	Entry     string `json:"entry"`
	File      string `json:"file"`
	SHA256    string `json:"sha256"`
	Registers []string `json:"registers"`
	AttrCount int    `json:"attr_count,omitempty"`
}

type hlslManifest struct {
	SchemaVersion         int              `json:"schema_version"`
	ExpectedWGSLSHA256    string           `json:"expected_wgsl_sha256"`
	ExpectedSPIRVSHA256   string           `json:"expected_spirv_sha256"`
	SpirvCrossRevision    string           `json:"spirv_cross_revision"`
	SpirvCrossBinarySHA   string           `json:"spirv_cross_binary_sha256"`
	SpirvCrossArgs        []string         `json:"spirv_cross_args"`
	Modules               []hlslModuleSpec `json:"modules"`
}

type expectedHLSLContract struct {
	registers []string
	attrCount int
}

var expectedHLSLContracts = map[string]expectedHLSLContract{
	"vertex:vs_quad":         {registers: []string{"b0"}, attrCount: 6},
	"vertex:vs_shadow":       {registers: []string{"b0"}, attrCount: 4},
	"vertex:vs_glyph":        {registers: []string{"b0"}, attrCount: 3},
	"vertex:vs_grad_mask":    {registers: []string{"b0"}, attrCount: 5},
	"vertex:vs_image":        {registers: []string{"b0"}, attrCount: 6},
	"vertex:vs_layer":        {registers: []string{"b0"}, attrCount: 5},
	"fragment:fs_atlas":      {registers: []string{"t0"}},
	"fragment:fs_quad":       {registers: []string{"t1"}},
	"fragment:fs_shadow":     {registers: []string{"t1"}},
	"fragment:fs_glyph":      {registers: []string{"t0", "t1"}},
	"fragment:fs_grad_mask":  {registers: []string{"t0", "t1"}},
	"fragment:fs_image":      {registers: []string{"s1", "t0", "t1"}},
	"fragment:fs_layer":      {registers: []string{"s1", "t0", "t1"}},
}

func spirvCrossArgs() []string {
	return []string{"-", "--hlsl", "--shader-model", "50"}
}

func extractSPVFromRepo(fsys fs.FS) (*extractedSPVRepo, error) {
	digestSrc, err := fs.ReadFile(fsys, spvDigestFileRel)
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", spvDigestFileRel, err)
	}
	wgslSHA, spirvSHA, err := parseDigestGoFile(digestSrc)
	if err != nil {
		return nil, err
	}
	spvSrc, err := fs.ReadFile(fsys, spvSourceFileRel)
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", spvSourceFileRel, err)
	}
	modules, err := parseSPVGoFile(spvSrc)
	if err != nil {
		return nil, err
	}
	if len(modules) != len(expectedHLSLContracts) {
		return nil, fmt.Errorf("extracted %d SPIR-V modules, want %d", len(modules), len(expectedHLSLContracts))
	}
	slices.SortFunc(modules, func(a, b spvModule) int {
		return cmp.Compare(a.canonicalKey(), b.canonicalKey())
	})
	for _, m := range modules {
		if _, ok := expectedHLSLContracts[m.canonicalKey()]; !ok {
			return nil, fmt.Errorf("unexpected SPIR-V module %q", m.canonicalKey())
		}
	}
	gotSPV := canonicalSPIRVSHA256(modules)
	if gotSPV != spirvSHA {
		return nil, fmt.Errorf("SPIR-V SHA-256 mismatch: computed %s, expected %s", gotSPV, spirvSHA)
	}
	return &extractedSPVRepo{
		wgslSHA256:  wgslSHA,
		spirvSHA256: spirvSHA,
		modules:     modules,
	}, nil
}

func parseDigestGoFile(src []byte) (wgslSHA, spirvSHA string, err error) {
	fset := gotoken.NewFileSet()
	file, err := goparser.ParseFile(fset, spvDigestFileRel, src, 0)
	if err != nil {
		return "", "", fmt.Errorf("parse %s: %w", spvDigestFileRel, err)
	}
	err = forEachTopLevelValue(file, gotoken.CONST, func(name string, value ast.Expr) error {
		switch name {
		case "ExpectedWGSLSHA256":
			v, parseErr := parseStringLit(value)
			if parseErr != nil {
				return fmt.Errorf("parse ExpectedWGSLSHA256: %w", parseErr)
			}
			wgslSHA = v
		case "ExpectedSPIRVSHA256":
			v, parseErr := parseStringLit(value)
			if parseErr != nil {
				return fmt.Errorf("parse ExpectedSPIRVSHA256: %w", parseErr)
			}
			spirvSHA = v
		}
		return nil
	})
	if err != nil {
		return "", "", err
	}
	if wgslSHA == "" || spirvSHA == "" {
		return "", "", fmt.Errorf("%s missing ExpectedWGSLSHA256 or ExpectedSPIRVSHA256", spvDigestFileRel)
	}
	return wgslSHA, spirvSHA, nil
}

func parseSPVGoFile(src []byte) ([]spvModule, error) {
	fset := gotoken.NewFileSet()
	file, err := goparser.ParseFile(fset, spvSourceFileRel, src, 0)
	if err != nil {
		return nil, fmt.Errorf("parse %s: %w", spvSourceFileRel, err)
	}
	arrays := make(map[string][]uint32)
	var tableExpr *ast.CompositeLit
	err = forEachTopLevelValue(file, gotoken.VAR, func(name string, value ast.Expr) error {
		if name == "precompiledSPIRVModules" {
			cl, ok := value.(*ast.CompositeLit)
			if !ok {
				return errors.New("precompiledSPIRVModules is not a composite literal")
			}
			tableExpr = cl
			return nil
		}
		if !strings.HasPrefix(name, "spv") {
			return nil
		}
		words, parseErr := parseUint32SliceLit(value)
		if parseErr != nil {
			return fmt.Errorf("parse %s: %w", name, parseErr)
		}
		arrays[name] = words
		return nil
	})
	if err != nil {
		return nil, err
	}
	if tableExpr == nil {
		return nil, fmt.Errorf("%s missing precompiledSPIRVModules table", spvSourceFileRel)
	}
	modules := make([]spvModule, 0, len(tableExpr.Elts))
	usedVars := make(map[string]bool, len(tableExpr.Elts))
	for _, elt := range tableExpr.Elts {
		cl, ok := elt.(*ast.CompositeLit)
		if !ok {
			return nil, errors.New("precompiledSPIRVModules entry is not a composite literal")
		}
		mod, varRef, parseErr := parseSPVEntry(cl, arrays)
		if parseErr != nil {
			return nil, parseErr
		}
		if usedVars[varRef] {
			return nil, fmt.Errorf("duplicate slice reference %s", varRef)
		}
		usedVars[varRef] = true
		modules = append(modules, mod)
	}
	if len(usedVars) != len(arrays) {
		return nil, fmt.Errorf("found %d spv* slices but table references %d", len(arrays), len(usedVars))
	}
	return modules, nil
}

func parseSPVEntry(cl *ast.CompositeLit, arrays map[string][]uint32) (spvModule, string, error) {
	var mod spvModule
	var varRef string
	for _, elt := range cl.Elts {
		kv, ok := elt.(*ast.KeyValueExpr)
		if !ok {
			return spvModule{}, "", errors.New("precompiledSPIRVModules entry contains non-keyed field")
		}
		key, ok := kv.Key.(*ast.Ident)
		if !ok {
			return spvModule{}, "", errors.New("precompiledSPIRVModules entry contains invalid key")
		}
		switch key.Name {
		case "stageName":
			v, err := parseStringLit(kv.Value)
			if err != nil {
				return spvModule{}, "", err
			}
			mod.Stage = v
		case "entry":
			v, err := parseStringLit(kv.Value)
			if err != nil {
				return spvModule{}, "", err
			}
			mod.Entry = v
		case "words":
			id, ok := kv.Value.(*ast.Ident)
			if !ok {
				return spvModule{}, "", errors.New("words field must be identifier")
			}
			varRef = id.Name
		}
	}
	if mod.Stage != stageVertex && mod.Stage != stageFragment {
		return spvModule{}, "", fmt.Errorf("invalid stage %q", mod.Stage)
	}
	if mod.Entry == "" || varRef == "" {
		return spvModule{}, "", errors.New("missing entry or words reference")
	}
	words, ok := arrays[varRef]
	if !ok {
		return spvModule{}, "", fmt.Errorf("unknown SPIR-V slice variable %q", varRef)
	}
	mod.Words = words
	return mod, varRef, nil
}

func forEachTopLevelValue(file *ast.File, tok gotoken.Token, fn func(name string, value ast.Expr) error) error {
	for _, decl := range file.Decls {
		gd, ok := decl.(*ast.GenDecl)
		if !ok || gd.Tok != tok {
			continue
		}
		for _, spec := range gd.Specs {
			vs, ok := spec.(*ast.ValueSpec)
			if !ok {
				continue
			}
			for i, name := range vs.Names {
				if i >= len(vs.Values) {
					continue
				}
				if err := fn(name.Name, vs.Values[i]); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

func parseStringLit(e ast.Expr) (string, error) {
	lit, ok := e.(*ast.BasicLit)
	if !ok || lit.Kind != gotoken.STRING {
		return "", errors.New("expected string literal")
	}
	return strconv.Unquote(lit.Value)
}

func parseUint32SliceLit(e ast.Expr) ([]uint32, error) {
	cl, ok := e.(*ast.CompositeLit)
	if !ok {
		return nil, errors.New("expected []uint32 composite literal")
	}
	out := make([]uint32, 0, len(cl.Elts))
	for _, elt := range cl.Elts {
		lit, ok := elt.(*ast.BasicLit)
		if !ok || lit.Kind != gotoken.INT {
			return nil, errors.New("expected integer literal in []uint32")
		}
		v, err := strconv.ParseUint(lit.Value, 0, 32)
		if err != nil {
			return nil, fmt.Errorf("parse uint32 %q: %w", lit.Value, err)
		}
		out = append(out, uint32(v))
	}
	return out, nil
}

func canonicalSPIRVSHA256(modules []spvModule) string {
	sorted := slices.Clone(modules)
	slices.SortFunc(sorted, func(a, b spvModule) int {
		return cmp.Compare(a.canonicalKey(), b.canonicalKey())
	})
	h := sha256.New()
	_, _ = h.Write([]byte(spvDigestPrefix))
	var wordBuf [4]byte
	for _, m := range sorted {
		_, _ = h.Write([]byte(m.Stage))
		_, _ = h.Write([]byte{':'})
		_, _ = h.Write([]byte(m.Entry))
		_, _ = h.Write([]byte{'\n'})
		_, _ = h.Write([]byte(strconv.Itoa(len(m.Words))))
		_, _ = h.Write([]byte{'\n'})
		for _, w := range m.Words {
			binary.LittleEndian.PutUint32(wordBuf[:], w)
			_, _ = h.Write(wordBuf[:])
		}
	}
	return hex.EncodeToString(h.Sum(nil))
}

func findSpirvCross() (string, error) {
	if runtime.GOOS == "js" {
		return "", errors.New("spirv-cross unavailable on js/wasm")
	}
	if envBin := os.Getenv("AMBI_SPIRV_CROSS_BIN"); envBin != "" {
		info, err := os.Stat(envBin)
		if err != nil || info.IsDir() {
			return "", fmt.Errorf("AMBI_SPIRV_CROSS_BIN %q is not a valid file", envBin)
		}
		return envBin, nil
	}
	if found, err := exec.LookPath("spirv-cross"); err == nil {
		return found, nil
	}
	for _, cand := range []string{"/opt/homebrew/bin/spirv-cross", "/usr/local/bin/spirv-cross", "/usr/bin/spirv-cross"} {
		if info, err := os.Stat(cand); err == nil && !info.IsDir() {
			return cand, nil
		}
	}
	return "", errors.New("spirv-cross not found (install spirv-cross or set AMBI_SPIRV_CROSS_BIN)")
}

func spirvCrossRevisionAndSHA256(ctx context.Context, bin string) (rev, sum string, err error) {
	if runtime.GOOS == "js" {
		return "", "", errors.New("spirv-cross unavailable on js/wasm")
	}
	cmd := exec.CommandContext(ctx, bin, "--revision")
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return "", "", fmt.Errorf("spirv-cross --revision failed: %w: %s", err, strings.TrimSpace(stderr.String()))
	}
	rev = strings.TrimSpace(stdout.String())
	if rev == "" {
		rev = strings.TrimSpace(stderr.String())
	}
	if rev == "" {
		return "", "", errors.New("spirv-cross --revision returned empty output")
	}
	absBin, err := filepath.Abs(bin)
	if err != nil {
		return "", "", err
	}
	raw, err := fs.ReadFile(os.DirFS(filepath.Dir(absBin)), filepath.Base(absBin))
	if err != nil {
		return "", "", fmt.Errorf("read spirv-cross binary %s: %w", absBin, err)
	}
	h := sha256.Sum256(raw)
	return rev, hex.EncodeToString(h[:]), nil
}

func transpileSPVToHLSL(ctx context.Context, spirvCrossBin, stage, entry string, words []uint32) (string, error) {
	if runtime.GOOS == "js" {
		return "", errors.New("spirv-cross unavailable on js/wasm")
	}
	raw := make([]byte, len(words)*4)
	for i, w := range words {
		binary.LittleEndian.PutUint32(raw[i*4:], w)
	}
	args := spirvCrossArgs()
	cmd := exec.CommandContext(ctx, spirvCrossBin, args...)
	cmd.Stdin = bytes.NewReader(raw)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return "", fmt.Errorf("spirv-cross failed for %s:%s: %w: %s", stage, entry, err, strings.TrimSpace(stderr.String()))
	}
	hlsl := stdout.String()
	if err := validateHLSLSM50(stage, entry, hlsl); err != nil {
		return "", err
	}
	return hlsl, nil
}

func validateHLSLSM50(stage, entry, hlsl string) error {
	key := stage + ":" + entry
	contract, ok := expectedHLSLContracts[key]
	if !ok {
		return fmt.Errorf("unknown shader module %q", key)
	}
	stripped := stripHLSLComments(hlsl)
	lower := strings.ToLower(stripped)
	if reRegisterSpace.MatchString(stripped) {
		return fmt.Errorf("%s: disallowed register space qualifier in HLSL SM 5.0", key)
	}
	if strings.Contains(lower, "nagasamplerheap") {
		return fmt.Errorf("%s: disallowed nagaSamplerHeap in HLSL SM 5.0", key)
	}
	if reSamplerArray.MatchString(stripped) {
		return fmt.Errorf("%s: disallowed SamplerState array in HLSL SM 5.0", key)
	}
	if strings.Contains(lower, "sv_instanceid") {
		return fmt.Errorf("%s: disallowed SV_InstanceID semantic", key)
	}
	if !reMainEntry.MatchString(stripped) {
		return fmt.Errorf("%s: missing entry point main(", key)
	}
	if err := validateTopLevelHLSLResources(key, stripped); err != nil {
		return err
	}
	gotRegs := extractHLSLRegisters(stripped)
	if !slices.Equal(gotRegs, contract.registers) {
		return fmt.Errorf("%s: register set mismatch: got %v, want %v", key, gotRegs, contract.registers)
	}
	if stage == stageVertex {
		if err := validateVertexInputSemantics(key, stripped, contract.attrCount); err != nil {
			return err
		}
	}
	return nil
}

func stripHLSLComments(src string) string {
	var b strings.Builder
	b.Grow(len(src))
	i := 0
	for i < len(src) {
		if i+1 < len(src) && src[i] == '/' && src[i+1] == '/' {
			for i < len(src) && src[i] != '\n' {
				i++
			}
			continue
		}
		if i+1 < len(src) && src[i] == '/' && src[i+1] == '*' {
			i += 2
			for i+1 < len(src) && !(src[i] == '*' && src[i+1] == '/') {
				if src[i] == '\n' {
					b.WriteByte('\n')
				}
				i++
			}
			i += 2
			continue
		}
		b.WriteByte(src[i])
		i++
	}
	return b.String()
}

func topLevelHLSLStatements(src string) []string {
	var stmts []string
	var cur strings.Builder
	braceDepth := 0
	parenDepth := 0
	for i := range len(src) {
		ch := src[i]
		switch ch {
		case '(':
			parenDepth++
			if braceDepth == 0 {
				cur.WriteByte(ch)
			}
		case ')':
			if braceDepth == 0 {
				cur.WriteByte(ch)
			}
			if parenDepth > 0 {
				parenDepth--
			}
		case '{':
			if braceDepth == 0 && parenDepth == 0 {
				if s := strings.TrimSpace(cur.String()); s != "" {
					stmts = append(stmts, s)
				}
				cur.Reset()
			}
			braceDepth++
		case '}':
			if braceDepth > 0 {
				braceDepth--
			}
		case ';':
			if braceDepth == 0 && parenDepth == 0 {
				if s := strings.TrimSpace(cur.String()); s != "" {
					stmts = append(stmts, s)
				}
				cur.Reset()
			}
		default:
			if braceDepth == 0 {
				cur.WriteByte(ch)
			}
		}
	}
	if s := strings.TrimSpace(cur.String()); s != "" {
		stmts = append(stmts, s)
	}
	return stmts
}

func isHLSLResourceDecl(stmt string) bool {
	tok := reLeadingIdent.FindString(stmt)
	if tok == "" {
		return false
	}
	lower := strings.ToLower(tok)
	switch lower {
	case "cbuffer", "tbuffer", "buffer", "structuredbuffer",
		"byteaddressbuffer", "appendstructuredbuffer", "consumestructuredbuffer":
		return true
	}
	return strings.HasPrefix(lower, "texture") ||
		strings.HasPrefix(lower, "sampler") ||
		strings.HasPrefix(lower, "rw")
}

func validateTopLevelHLSLResources(key, stripped string) error {
	for _, stmt := range topLevelHLSLStatements(stripped) {
		if !isHLSLResourceDecl(stmt) {
			continue
		}
		if !reRegisterBind.MatchString(stmt) {
			return fmt.Errorf("%s: top-level resource declaration missing register binding: %q", key, stmt)
		}
	}
	return nil
}

func extractHLSLRegisters(hlsl string) []string {
	matches := reRegisterBind.FindAllStringSubmatch(hlsl, -1)
	seen := make(map[string]bool, len(matches))
	out := make([]string, 0, len(matches))
	for _, m := range matches {
		reg := strings.ToLower(m[1])
		if !seen[reg] {
			seen[reg] = true
			out = append(out, reg)
		}
	}
	slices.Sort(out)
	return out
}

func validateVertexInputSemantics(key, hlsl string, attrCount int) error {
	m := reCrossInput.FindStringSubmatch(hlsl)
	if m == nil {
		return fmt.Errorf("%s: missing SPIRV_Cross_Input struct", key)
	}
	sems := reTexCoordSem.FindAllStringSubmatch(m[1], -1)
	if len(sems) != attrCount {
		return fmt.Errorf("%s: got %d TEXCOORD inputs, want %d", key, len(sems), attrCount)
	}
	indices := make([]int, 0, len(sems))
	for _, s := range sems {
		idx, err := strconv.Atoi(s[1])
		if err != nil {
			return fmt.Errorf("%s: invalid TEXCOORD index %q: %w", key, s[1], err)
		}
		indices = append(indices, idx)
	}
	slices.Sort(indices)
	for i := range attrCount {
		if indices[i] != i {
			return fmt.Errorf("%s: vertex input semantics %v != expected 0..%d", key, indices, attrCount-1)
		}
	}
	return nil
}

func sha256Hex(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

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
	manifest := hlslManifest{
		SchemaVersion:       1,
		ExpectedWGSLSHA256:  repo.wgslSHA256,
		ExpectedSPIRVSHA256: repo.spirvSHA256,
		SpirvCrossRevision:  rev,
		SpirvCrossBinarySHA: binSHA,
		SpirvCrossArgs:      spirvCrossArgs(),
		Modules:             make([]hlslModuleSpec, 0, len(repo.modules)),
	}
	for _, m := range repo.modules {
		hlsl, err := transpileSPVToHLSL(ctx, bin, m.Stage, m.Entry, m.Words)
		if err != nil {
			return err
		}
		fileName := m.hlslFileName()
		data := []byte(hlsl)
		if err := os.WriteFile(filepath.Join(outDir, fileName), data, 0o644); err != nil {
			return err
		}
		contract := expectedHLSLContracts[m.canonicalKey()]
		manifest.Modules = append(manifest.Modules, hlslModuleSpec{
			Stage:     m.Stage,
			Entry:     m.Entry,
			File:      fileName,
			SHA256:    sha256Hex(data),
			Registers: slices.Clone(contract.registers),
			AttrCount: contract.attrCount,
		})
	}
	raw, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		return err
	}
	raw = append(raw, '\n')
	manifestPath := filepath.Join(rootDir, filepath.FromSlash(hlslManifestRel))
	if err := os.WriteFile(manifestPath, raw, 0o644); err != nil {
		return err
	}
	return nil
}

func loadEmbeddedHLSLManifest() (*hlslManifest, map[string]string, error) {
	raw, err := fs.ReadFile(embeddedHLSLFS, embedManifest)
	if err != nil {
		return nil, nil, fmt.Errorf("read embedded %s: %w", embedManifest, err)
	}
	var m hlslManifest
	if err := json.Unmarshal(raw, &m); err != nil {
		return nil, nil, fmt.Errorf("decode embedded %s: %w", embedManifest, err)
	}
	if len(m.Modules) != len(expectedHLSLContracts) {
		return nil, nil, fmt.Errorf("embedded manifest has %d modules, want %d", len(m.Modules), len(expectedHLSLContracts))
	}
	sources := make(map[string]string, len(m.Modules))
	for _, spec := range m.Modules {
		key := spec.Stage + ":" + spec.Entry
		contract, ok := expectedHLSLContracts[key]
		if !ok {
			return nil, nil, fmt.Errorf("unexpected module %q in manifest", key)
		}
		if _, dup := sources[key]; dup {
			return nil, nil, fmt.Errorf("duplicate module %q in manifest", key)
		}
		rel := embedHLSLDir + "/" + spec.File
		data, err := fs.ReadFile(embeddedHLSLFS, rel)
		if err != nil {
			return nil, nil, fmt.Errorf("read embedded %s: %w", rel, err)
		}
		if got := sha256Hex(data); got != spec.SHA256 {
			return nil, nil, fmt.Errorf("%s SHA-256 mismatch: got %s, manifest %s", key, got, spec.SHA256)
		}
		if !slices.Equal(spec.Registers, contract.registers) {
			return nil, nil, fmt.Errorf("%s manifest registers %v != expected %v", key, spec.Registers, contract.registers)
		}
		if spec.AttrCount != contract.attrCount {
			return nil, nil, fmt.Errorf("%s manifest attr_count %d != expected %d", key, spec.AttrCount, contract.attrCount)
		}
		text := string(data)
		if err := validateHLSLSM50(spec.Stage, spec.Entry, text); err != nil {
			return nil, nil, err
		}
		sources[key] = text
	}
	return &m, sources, nil
}

func checkHLSLSync(rootDir string) error {
	manifest, _, err := loadEmbeddedHLSLManifest()
	if err != nil {
		return err
	}
	repo, err := extractSPVFromRepo(os.DirFS(rootDir))
	if err != nil {
		return err
	}
	if manifest.ExpectedWGSLSHA256 != repo.wgslSHA256 {
		return fmt.Errorf("WGSL SHA-256 mismatch: manifest %s, repo %s", manifest.ExpectedWGSLSHA256, repo.wgslSHA256)
	}
	if manifest.ExpectedSPIRVSHA256 != repo.spirvSHA256 {
		return fmt.Errorf("SPIR-V SHA-256 mismatch: manifest %s, repo %s", manifest.ExpectedSPIRVSHA256, repo.spirvSHA256)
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
