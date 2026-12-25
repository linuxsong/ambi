package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"go/format"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
)

const (
	nagaManifestRel   = "internal/gen/wgsl2glsl/naga_driver/Cargo.toml"
	fbFlipFragExpr    = "vec4(gl_FragCoord.x, u_fb_flip.y + gl_FragCoord.y * u_fb_flip.x, gl_FragCoord.z, gl_FragCoord.w)"
	vsMainOrig        = "void main() {"
	vsMainRenamed     = "void _ambi_vs_main() {"
	vsMainWrapperTail = "\nvoid main() {\n    _ambi_vs_main();\n    gl_Position.y *= -u_fb_flip.x;\n    gl_Position.z = gl_Position.z * 2.0 - gl_Position.w;\n}\n"
)

var (
	deadFragCoordCtorRE = regexp.MustCompile(`([A-Za-z_][A-Za-z0-9_]*\()gl_FragCoord(\s*[,)])`)
	programsBlockRE     = regexp.MustCompile(`(?s)export const PROGRAMS = Object\.freeze\(\{\n(.*?)\n\}\);`)
	deepFreezeRE        = regexp.MustCompile(`(?ms)^  "[^"]+": deepFreeze\((\{.*?\n  \})\),$`)
)

type generatedAssets struct {
	wgslSHA256 string
	jsBytes    []byte
	goBytes    []byte
	programs   []compiledProgram
}

type uniformFieldMeta struct {
	Name   string `json:"name"`
	Offset int    `json:"offset"`
	Size   int    `json:"size"`
}

type uniformBlockMeta struct {
	Group        int                `json:"group"`
	Binding      int                `json:"binding"`
	BlockName    string             `json:"blockName"`
	BindingPoint int                `json:"bindingPoint"`
	MinByteSize  int                `json:"minByteSize"`
	Fields       []uniformFieldMeta `json:"fields"`
}

type samplerMeta struct {
	Group          int    `json:"group"`
	Binding        int    `json:"binding"`
	SamplerGroup   int    `json:"samplerGroup"`
	SamplerBinding int    `json:"samplerBinding"`
	UniformName    string `json:"uniformName"`
	TextureUnit    int    `json:"textureUnit"`
	NeedsSampler   bool   `json:"needsSampler"`
	Unfilterable   bool   `json:"unfilterable"`
}

type vertexAttribMeta struct {
	Location       int    `json:"location"`
	Name           string `json:"name"`
	WGSLName       string `json:"wgslName"`
	Components     int    `json:"components"`
	ScalarType     string `json:"scalarType"`
	Normalized     bool   `json:"normalized"`
	Offset         int    `json:"offset"`
	Stride         int    `json:"stride"`
	Divisor        int    `json:"divisor"`
	UsedInFragment bool   `json:"usedInFragment"`
}

type fragmentOutputMeta struct {
	Location int    `json:"location"`
	Name     string `json:"name"`
}

type compiledProgram struct {
	Key             string               `json:"key"`
	VertexEntry     string               `json:"vertexEntry"`
	FragmentEntry   string               `json:"fragmentEntry"`
	VertexGLSL      string               `json:"vertexGLSL"`
	FragmentGLSL    string               `json:"fragmentGLSL"`
	FBFlipUniform   string               `json:"fbFlipUniform"`
	UsesFragCoord   bool                 `json:"usesFragCoord"`
	Premultiplied   bool                 `json:"premultiplied"`
	UniformBlocks   []uniformBlockMeta   `json:"uniformBlocks"`
	Samplers        []samplerMeta        `json:"samplers"`
	VertexAttribs   []vertexAttribMeta   `json:"vertexAttribs"`
	FragmentOutputs []fragmentOutputMeta `json:"fragmentOutputs"`
}

type nagaUniformBlock struct {
	Group        int                `json:"group"`
	Binding      int                `json:"binding"`
	BlockName    string             `json:"blockName"`
	BindingPoint int                `json:"bindingPoint"`
	MinByteSize  int                `json:"minByteSize"`
	InVertex     bool               `json:"inVertex"`
	InFragment   bool               `json:"inFragment"`
	Fields       []uniformFieldMeta `json:"fields"`
}

type nagaSampler struct {
	Group          int    `json:"group"`
	Binding        int    `json:"binding"`
	SamplerGroup   int    `json:"samplerGroup"`
	SamplerBinding int    `json:"samplerBinding"`
	UniformName    string `json:"uniformName"`
	NeedsSampler   bool   `json:"needsSampler"`
	InVertex       bool   `json:"inVertex"`
	InFragment     bool   `json:"inFragment"`
}

type nagaVertexAttrib struct {
	Location       int    `json:"location"`
	Name           string `json:"name"`
	WGSLName       string `json:"wgslName"`
	Components     int    `json:"components"`
	ScalarType     string `json:"scalarType"`
	UsedInFragment bool   `json:"usedInFragment"`
}

type nagaProgram struct {
	Key             string               `json:"key"`
	VertexEntry     string               `json:"vertexEntry"`
	FragmentEntry   string               `json:"fragmentEntry"`
	VertexGLSL      string               `json:"vertexGLSL"`
	FragmentGLSL    string               `json:"fragmentGLSL"`
	UsesFragCoord   bool                 `json:"usesFragCoord"`
	UniformBlocks   []nagaUniformBlock   `json:"uniformBlocks"`
	Samplers        []nagaSampler        `json:"samplers"`
	VertexAttribs   []nagaVertexAttrib   `json:"vertexAttribs"`
	FragmentOutputs []fragmentOutputMeta `json:"fragmentOutputs"`
}

type driverSpec struct {
	exe  string
	args []string
}

func defaultNagaTargetDir() string {
	if envDir := os.Getenv("AMBI_NAGA_TARGET_DIR"); envDir != "" {
		return envDir
	}
	if cacheDir, err := os.UserCacheDir(); err == nil && cacheDir != "" {
		return filepath.Join(cacheDir, "ambi", "wgsl2glsl-naga-target")
	}
	return filepath.Join(os.TempDir(), fmt.Sprintf("ambi-wgsl2glsl-naga-target-%d", os.Getuid()))
}

func findNagaDriver(manifestPath string) (driverSpec, error) {
	if runtime.GOOS == "js" {
		return driverSpec{}, errors.New("naga_driver unavailable on js/wasm")
	}
	if prebuilt := os.Getenv("AMBI_NAGA_DRIVER_BIN"); prebuilt != "" {
		info, err := os.Stat(prebuilt) //nolint:gosec // G703: caller explicitly selects local prebuilt binary via AMBI_NAGA_DRIVER_BIN.
		if err != nil || info.IsDir() {
			return driverSpec{}, fmt.Errorf("AMBI_NAGA_DRIVER_BIN %q is not a valid file", prebuilt)
		}
		return driverSpec{exe: prebuilt}, nil
	}
	info, err := os.Stat(manifestPath)
	if err != nil || info.IsDir() {
		return driverSpec{}, fmt.Errorf("naga_driver manifest %q not found", manifestPath)
	}
	cargoBin, err := findCargoBin()
	if err != nil {
		return driverSpec{}, err
	}
	return driverSpec{
		exe: cargoBin,
		args: []string{
			"run", "--quiet", "--offline", "--locked",
			"--manifest-path", manifestPath,
			"--target-dir", defaultNagaTargetDir(),
			"--",
		},
	}, nil
}

func findCargoBin() (string, error) {
	if envCargo := os.Getenv("AMBI_CARGO"); envCargo != "" {
		found, err := exec.LookPath(envCargo)
		if err != nil {
			return "", fmt.Errorf("AMBI_CARGO %q unavailable: %w", envCargo, err)
		}
		return found, nil
	}
	if found, err := exec.LookPath("cargo"); err == nil {
		return found, nil
	}
	candidates := []string{"/opt/homebrew/opt/rustup/bin/cargo"}
	if home, err := os.UserHomeDir(); err == nil {
		cargoName := "cargo"
		if runtime.GOOS == "windows" {
			cargoName = "cargo.exe"
		}
		candidates = append(candidates, filepath.Join(home, ".cargo", "bin", cargoName))
	}
	for _, cand := range candidates {
		if info, err := os.Stat(cand); err == nil && !info.IsDir() {
			return cand, nil
		}
	}
	return "", errors.New("cargo not found (set AMBI_CARGO or AMBI_NAGA_DRIVER_BIN)")
}

func prependPathEnv(env []string, dir string) []string {
	out := make([]string, 0, len(env)+1)
	found := false
	for _, entry := range env {
		key, val, ok := strings.Cut(entry, "=")
		if ok && strings.EqualFold(key, "PATH") {
			out = append(out, key+"="+dir+string(os.PathListSeparator)+val)
			found = true
			continue
		}
		out = append(out, entry)
	}
	if !found {
		out = append(out, "PATH="+dir)
	}
	return out
}

func generate(rootDir string, fsys fs.FS) (*generatedAssets, error) {
	repo, err := extractFromFS(fsys)
	if err != nil {
		return nil, err
	}
	return compileRepo(manifestAbsPath(rootDir), repo)
}

func compileRepo(manifestPath string, repo *extractedRepo) (*generatedAssets, error) {
	specByKey := make(map[string]pipelineSpec, len(repo.pipelines))
	reqArgs := make([]string, 0, len(repo.pipelines))
	for _, ps := range repo.pipelines {
		key := ps.vertexEntry + ":" + ps.fragmentEntry
		if _, dup := specByKey[key]; dup {
			return nil, fmt.Errorf("duplicate pipeline key %q", key)
		}
		specByKey[key] = ps
		reqArgs = append(reqArgs, key+"="+key)
	}
	slices.Sort(reqArgs)

	nagaProgs, err := runNagaDriver(manifestPath, repo.shaderSource, reqArgs)
	if err != nil {
		return nil, err
	}
	return assembleAssets(repo.wgslSHA256, specByKey, nagaProgs)
}

func runNagaDriver(manifestPath, wgsl string, reqArgs []string) ([]nagaProgram, error) {
	driver, err := findNagaDriver(manifestPath)
	if err != nil {
		return nil, err
	}
	args := make([]string, 0, len(driver.args)+1+len(reqArgs))
	args = append(args, driver.args...)
	args = append(args, "-")
	args = append(args, reqArgs...)

	cmd := exec.CommandContext(context.Background(), driver.exe, args...) //nolint:gosec // G204: offline build tool runs local cargo or AMBI_NAGA_DRIVER_BIN.
	if os.Getenv("AMBI_NAGA_DRIVER_BIN") == "" {
		cmd.Env = prependPathEnv(os.Environ(), filepath.Dir(driver.exe))
	}
	cmd.Stdin = strings.NewReader(wgsl)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return nil, fmt.Errorf("naga_driver failed: %w: %s", err, strings.TrimSpace(stderr.String()))
	}
	var out []nagaProgram
	if err := json.Unmarshal(stdout.Bytes(), &out); err != nil {
		return nil, fmt.Errorf("decode naga_driver JSON: %w", err)
	}
	return out, nil
}

func assembleAssets(wgslSHA256 string, specByKey map[string]pipelineSpec, nagaProgs []nagaProgram) (*generatedAssets, error) {
	if len(nagaProgs) != len(specByKey) {
		return nil, fmt.Errorf("naga_driver returned %d programs, want %d", len(nagaProgs), len(specByKey))
	}
	texUnits := assignGlobalTextureUnits(nagaProgs)
	programs := make([]compiledProgram, 0, len(nagaProgs))
	seenKeys := make(map[string]bool, len(nagaProgs))
	for i := range nagaProgs {
		np := &nagaProgs[i]
		if seenKeys[np.Key] {
			return nil, fmt.Errorf("duplicate pipeline key %q from naga_driver", np.Key)
		}
		seenKeys[np.Key] = true
		ps, ok := specByKey[np.Key]
		if !ok {
			return nil, fmt.Errorf("unexpected pipeline key %q from naga_driver", np.Key)
		}
		prog, err := validateAndEnrichProgram(np, ps, texUnits)
		if err != nil {
			return nil, err
		}
		programs = append(programs, prog)
	}
	slices.SortFunc(programs, func(a, b compiledProgram) int {
		return strings.Compare(a.Key, b.Key)
	})
	jsBytes, err := renderJSMModule(wgslSHA256, programs)
	if err != nil {
		return nil, err
	}
	jsSum := sha256.Sum256(jsBytes)
	goBytes, err := renderGoFile(wgslSHA256, hex.EncodeToString(jsSum[:]))
	if err != nil {
		return nil, err
	}
	return &generatedAssets{
		wgslSHA256: wgslSHA256,
		jsBytes:    jsBytes,
		goBytes:    goBytes,
		programs:   programs,
	}, nil
}

func assignGlobalTextureUnits(progs []nagaProgram) map[[2]int]int {
	seen := make(map[[2]int]bool)
	var keys [][2]int
	for i := range progs {
		for _, s := range progs[i].Samplers {
			k := [2]int{s.Group, s.Binding}
			if !seen[k] {
				seen[k] = true
				keys = append(keys, k)
			}
		}
	}
	slices.SortFunc(keys, func(a, b [2]int) int {
		if a[0] != b[0] {
			return a[0] - b[0]
		}
		return a[1] - b[1]
	})
	units := make(map[[2]int]int, len(keys))
	for i, k := range keys {
		units[k] = i
	}
	return units
}

func validateAndEnrichProgram(np *nagaProgram, ps pipelineSpec, texUnits map[[2]int]int) (compiledProgram, error) {
	vertGLSL, err := injectVertexFBFlip(np.VertexGLSL)
	if err != nil {
		return compiledProgram{}, fmt.Errorf("%s vertex: %w", np.Key, err)
	}
	fragGLSL, err := injectFragmentFBFlip(np.FragmentGLSL, np.UsesFragCoord)
	if err != nil {
		return compiledProgram{}, fmt.Errorf("%s fragment: %w", np.Key, err)
	}
	blocks, err := validateAndConvertUniformBlocks(np, ps)
	if err != nil {
		return compiledProgram{}, err
	}
	samplers, err := enrichSamplers(np, ps, texUnits)
	if err != nil {
		return compiledProgram{}, err
	}
	attribs, err := enrichVertexAttribs(np, ps)
	if err != nil {
		return compiledProgram{}, err
	}
	if len(np.FragmentOutputs) != 1 || np.FragmentOutputs[0].Location != 0 || np.FragmentOutputs[0].Name == "" {
		return compiledProgram{}, fmt.Errorf("pipeline %s unexpected fragment outputs: %+v", np.Key, np.FragmentOutputs)
	}
	return compiledProgram{
		Key:             np.Key,
		VertexEntry:     np.VertexEntry,
		FragmentEntry:   np.FragmentEntry,
		VertexGLSL:      vertGLSL,
		FragmentGLSL:    fragGLSL,
		FBFlipUniform:   "u_fb_flip",
		UsesFragCoord:   np.UsesFragCoord,
		Premultiplied:   ps.premultiplied,
		UniformBlocks:   blocks,
		Samplers:        samplers,
		VertexAttribs:   attribs,
		FragmentOutputs: np.FragmentOutputs,
	}, nil
}

// injectVertexFBFlip wraps naga's vertex main() inside _ambi_vs_main() so every
// early return path still executes the Y-flip and Z-range remap exactly once.
func injectVertexFBFlip(glsl string) (string, error) {
	if !strings.HasPrefix(glsl, "#version 300 es\n") {
		return "", errors.New("missing #version 300 es header")
	}
	if !strings.Contains(glsl, "gl_Position = ") {
		return "", errors.New("vertex shader missing gl_Position assignment")
	}
	if strings.Contains(glsl, "_ambi_vs_main") {
		return "", errors.New("vertex shader already contains _ambi_vs_main")
	}
	if count := strings.Count(glsl, vsMainOrig); count != 1 {
		return "", fmt.Errorf("expected exactly 1 %q in vertex shader, got %d", vsMainOrig, count)
	}
	withUniform, err := insertFBFlipUniform(glsl)
	if err != nil {
		return "", err
	}
	wrapped := strings.Replace(withUniform, vsMainOrig, vsMainRenamed, 1)
	if !strings.HasSuffix(wrapped, "\n") {
		wrapped += "\n"
	}
	return wrapped + vsMainWrapperTail, nil
}

func injectFragmentFBFlip(glsl string, usesFragCoord bool) (string, error) {
	if !strings.HasPrefix(glsl, "#version 300 es\n") {
		return "", errors.New("missing #version 300 es header")
	}
	if !usesFragCoord {
		if strings.Contains(glsl, "u_fb_flip") {
			return "", errors.New("fragment shader without gl_FragCoord use must not declare u_fb_flip")
		}
		if !strings.Contains(glsl, "gl_FragCoord") {
			return glsl, nil
		}
		// Naga may still construct the entry input struct with gl_FragCoord even
		// when the position field is unused; replace that dead constructor arg.
		matches := deadFragCoordCtorRE.FindAllStringIndex(glsl, -1)
		if len(matches) != 1 {
			return "", fmt.Errorf("usesFragCoord=false but found %d non-trivial gl_FragCoord references", len(matches))
		}
		cleaned := deadFragCoordCtorRE.ReplaceAllString(glsl, "${1}vec4(0.0)${2}")
		if strings.Contains(cleaned, "gl_FragCoord") {
			return "", errors.New("usesFragCoord=false shader still references gl_FragCoord after cleanup")
		}
		return cleaned, nil
	}
	withUniform, err := insertFBFlipUniform(glsl)
	if err != nil {
		return "", err
	}
	count := strings.Count(withUniform, "gl_FragCoord")
	if count != 1 {
		return "", fmt.Errorf("expected exactly 1 gl_FragCoord occurrence, got %d", count)
	}
	return strings.Replace(withUniform, "gl_FragCoord", fbFlipFragExpr, 1), nil
}

func insertFBFlipUniform(glsl string) (string, error) {
	if strings.Contains(glsl, "u_fb_flip") {
		return "", errors.New("shader already contains u_fb_flip")
	}
	const anchor = "precision highp int;\n"
	if strings.Count(glsl, anchor) != 1 {
		return "", fmt.Errorf("expected exactly 1 %q anchor", anchor)
	}
	return strings.Replace(glsl, anchor, anchor+"uniform vec2 u_fb_flip;\n", 1), nil
}

func validateAndConvertUniformBlocks(np *nagaProgram, ps pipelineSpec) ([]uniformBlockMeta, error) {
	out := make([]uniformBlockMeta, 0, len(np.UniformBlocks))
	for i := range np.UniformBlocks {
		b := &np.UniformBlocks[i]
		entry := findBGLEntry(ps.layout, b.Group, b.Binding)
		if entry == nil || !entry.isUniformBuf {
			return nil, fmt.Errorf("pipeline %s uniform block %s (@group(%d) @binding(%d)) missing from layout %s",
				np.Key, b.BlockName, b.Group, b.Binding, ps.layout.label)
		}
		if err := checkStageVisibility(np.Key, b.BlockName, b.Group, b.Binding, entry.visMask, b.InVertex, b.InFragment); err != nil {
			return nil, err
		}
		out = append(out, uniformBlockMeta{
			Group:        b.Group,
			Binding:      b.Binding,
			BlockName:    b.BlockName,
			BindingPoint: b.BindingPoint,
			MinByteSize:  b.MinByteSize,
			Fields:       b.Fields,
		})
	}
	return out, nil
}

func enrichSamplers(np *nagaProgram, ps pipelineSpec, texUnits map[[2]int]int) ([]samplerMeta, error) {
	if len(np.Samplers) == 0 {
		return nil, nil
	}
	out := make([]samplerMeta, 0, len(np.Samplers))
	for _, s := range np.Samplers {
		entry := findBGLEntry(ps.layout, s.Group, s.Binding)
		if entry == nil || entry.textureSample == "" {
			return nil, fmt.Errorf("pipeline %s texture %s (@group(%d) @binding(%d)) missing texture binding in layout %s",
				np.Key, s.UniformName, s.Group, s.Binding, ps.layout.label)
		}
		if err := checkStageVisibility(np.Key, s.UniformName, s.Group, s.Binding, entry.visMask, s.InVertex, s.InFragment); err != nil {
			return nil, err
		}
		if s.NeedsSampler {
			sampEntry := findBGLEntry(ps.layout, s.SamplerGroup, s.SamplerBinding)
			if sampEntry == nil || !sampEntry.isSampler {
				return nil, fmt.Errorf("pipeline %s sampler (@group(%d) @binding(%d)) missing from layout %s",
					np.Key, s.SamplerGroup, s.SamplerBinding, ps.layout.label)
			}
			if err := checkStageVisibility(np.Key, s.UniformName+" sampler", s.SamplerGroup, s.SamplerBinding, sampEntry.visMask, s.InVertex, s.InFragment); err != nil {
				return nil, err
			}
		}
		out = append(out, samplerMeta{
			Group:          s.Group,
			Binding:        s.Binding,
			SamplerGroup:   s.SamplerGroup,
			SamplerBinding: s.SamplerBinding,
			UniformName:    s.UniformName,
			TextureUnit:    texUnits[[2]int{s.Group, s.Binding}],
			NeedsSampler:   s.NeedsSampler,
			Unfilterable:   entry.textureSample == "unfilterable-float",
		})
	}
	return out, nil
}

func checkStageVisibility(key, name string, group, binding int, mask uint8, inVS, inFS bool) error {
	if inVS && mask&visVertex == 0 {
		return fmt.Errorf("pipeline %s uses %s (@group(%d) @binding(%d)) without vertex visibility", key, name, group, binding)
	}
	if inFS && mask&visFragment == 0 {
		return fmt.Errorf("pipeline %s uses %s (@group(%d) @binding(%d)) without fragment visibility", key, name, group, binding)
	}
	return nil
}

func enrichVertexAttribs(np *nagaProgram, ps pipelineSpec) ([]vertexAttribMeta, error) {
	if uint64(len(np.VertexAttribs))*16 != ps.strideBytes {
		return nil, fmt.Errorf("pipeline %s stride %d != %d vertex attributes * 16", np.Key, ps.strideBytes, len(np.VertexAttribs))
	}
	out := make([]vertexAttribMeta, len(np.VertexAttribs))
	for i, a := range np.VertexAttribs {
		if a.Location != i {
			return nil, fmt.Errorf("pipeline %s vertex @location must be contiguous 0..%d, got %d", np.Key, len(np.VertexAttribs)-1, a.Location)
		}
		if a.Components != 4 || a.ScalarType != "f32" {
			return nil, fmt.Errorf("pipeline %s vertex @location(%d) must be vec4<f32>, got %s x%d", np.Key, a.Location, a.ScalarType, a.Components)
		}
		out[i] = vertexAttribMeta{
			Location:       a.Location,
			Name:           a.Name,
			WGSLName:       a.WGSLName,
			Components:     a.Components,
			ScalarType:     a.ScalarType,
			Normalized:     false,
			Offset:         a.Location * 16,
			Stride:         int(ps.strideBytes),
			Divisor:        1,
			UsedInFragment: a.UsedInFragment,
		}
	}
	return out, nil
}

func verifyGeneratedProgramsMetadata(repo *extractedRepo, jsBytes []byte) error {
	blockMatch := programsBlockRE.FindSubmatch(jsBytes)
	if blockMatch == nil {
		return errors.New("webgl2_shaders_gen.mjs missing PROGRAMS block")
	}
	matches := deepFreezeRE.FindAllSubmatch(blockMatch[1], -1)
	byKey := make(map[string]compiledProgram, len(matches))
	for _, m := range matches {
		var p compiledProgram
		if err := json.Unmarshal(m[1], &p); err != nil {
			return fmt.Errorf("decode generated program metadata: %w", err)
		}
		if _, dup := byKey[p.Key]; dup {
			return fmt.Errorf("duplicate generated program key %q", p.Key)
		}
		byKey[p.Key] = p
	}
	if len(byKey) != len(repo.pipelines) {
		return fmt.Errorf("generated program count %d != extracted pipeline count %d", len(byKey), len(repo.pipelines))
	}
	for _, ps := range repo.pipelines {
		key := ps.vertexEntry + ":" + ps.fragmentEntry
		p, ok := byKey[key]
		if !ok {
			return fmt.Errorf("generated assets missing pipeline %q", key)
		}
		if p.Premultiplied != ps.premultiplied {
			return fmt.Errorf("pipeline %s premultiplied=%v != %v", key, p.Premultiplied, ps.premultiplied)
		}
		if uint64(len(p.VertexAttribs))*16 != ps.strideBytes {
			return fmt.Errorf("pipeline %s vertex attrib count %d * 16 != stride %d", key, len(p.VertexAttribs), ps.strideBytes)
		}
		for _, a := range p.VertexAttribs {
			if a.Stride != int(ps.strideBytes) {
				return fmt.Errorf("pipeline %s attrib %s stride=%d != %d", key, a.Name, a.Stride, ps.strideBytes)
			}
		}
		if err := verifyCompiledProgramLayout(&p, ps); err != nil {
			return err
		}
	}
	return nil
}

func verifyCompiledProgramLayout(p *compiledProgram, ps pipelineSpec) error {
	for _, b := range p.UniformBlocks {
		entry := findBGLEntry(ps.layout, b.Group, b.Binding)
		if entry == nil || !entry.isUniformBuf {
			return fmt.Errorf("pipeline %s uniform block %s missing from layout %s", p.Key, b.BlockName, ps.layout.label)
		}
		if err := checkStageVisibility(p.Key, b.BlockName, b.Group, b.Binding, entry.visMask,
			strings.Contains(p.VertexGLSL, b.BlockName), strings.Contains(p.FragmentGLSL, b.BlockName)); err != nil {
			return err
		}
	}
	for _, s := range p.Samplers {
		entry := findBGLEntry(ps.layout, s.Group, s.Binding)
		if entry == nil || entry.textureSample == "" {
			return fmt.Errorf("pipeline %s sampler %s missing from layout %s", p.Key, s.UniformName, ps.layout.label)
		}
		if wantUnfilt := entry.textureSample == "unfilterable-float"; s.Unfilterable != wantUnfilt {
			return fmt.Errorf("pipeline %s sampler %s unfilterable=%v != %v", p.Key, s.UniformName, s.Unfilterable, wantUnfilt)
		}
		inVS := strings.Contains(p.VertexGLSL, s.UniformName)
		inFS := strings.Contains(p.FragmentGLSL, s.UniformName)
		if err := checkStageVisibility(p.Key, s.UniformName, s.Group, s.Binding, entry.visMask, inVS, inFS); err != nil {
			return err
		}
		if s.NeedsSampler {
			se := findBGLEntry(ps.layout, s.SamplerGroup, s.SamplerBinding)
			if se == nil || !se.isSampler {
				return fmt.Errorf("pipeline %s sampler binding (%d,%d) missing from layout %s", p.Key, s.SamplerGroup, s.SamplerBinding, ps.layout.label)
			}
			if err := checkStageVisibility(p.Key, s.UniformName+" sampler", s.SamplerGroup, s.SamplerBinding, se.visMask, inVS, inFS); err != nil {
				return err
			}
		}
	}
	return nil
}

func findBGLEntry(pl pipelineLayoutSpec, group, binding int) *bglEntrySpec {
	if group < 0 || group >= len(pl.groups) {
		return nil
	}
	for i := range pl.groups[group].entries {
		if pl.groups[group].entries[i].binding == binding {
			return &pl.groups[group].entries[i]
		}
	}
	return nil
}

const sha256JSImpl = `const SHA256_K = new Uint32Array([
  0x428a2f98, 0x71374491, 0xb5c0fbcf, 0xe9b5dba5, 0x3956c25b, 0x59f111f1, 0x923f82a4, 0xab1c5ed5,
  0xd807aa98, 0x12835b01, 0x243185be, 0x550c7dc3, 0x72be5d74, 0x80deb1fe, 0x9bdc06a7, 0xc19bf174,
  0xe49b69c1, 0xefbe4786, 0x0fc19dc6, 0x240ca1cc, 0x2de92c6f, 0x4a7484aa, 0x5cb0a9dc, 0x76f988da,
  0x983e5152, 0xa831c66d, 0xb00327c8, 0xbf597fc7, 0xc6e00bf3, 0xd5a79147, 0x06ca6351, 0x14292967,
  0x27b70a85, 0x2e1b2138, 0x4d2c6dfc, 0x53380d13, 0x650a7354, 0x766a0abb, 0x81c2c92e, 0x92722c85,
  0xa2bfe8a1, 0xa81a664b, 0xc24b8b70, 0xc76c51a3, 0xd192e819, 0xd6990624, 0xf40e3585, 0x106aa070,
  0x19a4c116, 0x1e376c08, 0x2748774c, 0x34b0bcb5, 0x391c0cb3, 0x4ed8aa4a, 0x5b9cca4f, 0x682e6ff3,
  0x748f82ee, 0x78a5636f, 0x84c87814, 0x8cc70208, 0x90befffa, 0xa4506ceb, 0xbef9a3f7, 0xc67178f2,
]);

export function sha256Hex(utf8String) {
  const bytes = new TextEncoder().encode(utf8String);
  const len = bytes.length;
  const paddedLen = Math.ceil((len + 9) / 64) * 64;
  const padded = new Uint8Array(paddedLen);
  padded.set(bytes);
  padded[len] = 0x80;
  const bitLenHi = Math.floor((len * 8) / 0x100000000);
  const bitLenLo = (len * 8) >>> 0;
  const view = new DataView(padded.buffer);
  view.setUint32(paddedLen - 8, bitLenHi, false);
  view.setUint32(paddedLen - 4, bitLenLo, false);

  let h0 = 0x6a09e667;
  let h1 = 0xbb67ae85;
  let h2 = 0x3c6ef372;
  let h3 = 0xa54ff53a;
  let h4 = 0x510e527f;
  let h5 = 0x9b05688c;
  let h6 = 0x1f83d9ab;
  let h7 = 0x5be0cd19;
  const w = new Uint32Array(64);
  const rotr = (v, n) => (v >>> n) | (v << (32 - n));

  for (let off = 0; off < paddedLen; off += 64) {
    for (let i = 0; i < 16; i++) {
      w[i] = view.getUint32(off + i * 4, false);
    }
    for (let i = 16; i < 64; i++) {
      const s0 = rotr(w[i - 15], 7) ^ rotr(w[i - 15], 18) ^ (w[i - 15] >>> 3);
      const s1 = rotr(w[i - 2], 17) ^ rotr(w[i - 2], 19) ^ (w[i - 2] >>> 10);
      w[i] = (w[i - 16] + s0 + w[i - 7] + s1) >>> 0;
    }
    let a = h0, b = h1, c = h2, d = h3, e = h4, f = h5, g = h6, h = h7;
    for (let i = 0; i < 64; i++) {
      const S1 = rotr(e, 6) ^ rotr(e, 11) ^ rotr(e, 25);
      const ch = (e & f) ^ (~e & g);
      const temp1 = (h + S1 + ch + SHA256_K[i] + w[i]) >>> 0;
      const S0 = rotr(a, 2) ^ rotr(a, 13) ^ rotr(a, 22);
      const maj = (a & b) ^ (a & c) ^ (b & c);
      const temp2 = (S0 + maj) >>> 0;
      h = g; g = f; f = e; e = (d + temp1) >>> 0;
      d = c; c = b; b = a; a = (temp1 + temp2) >>> 0;
    }
    h0 = (h0 + a) >>> 0; h1 = (h1 + b) >>> 0; h2 = (h2 + c) >>> 0; h3 = (h3 + d) >>> 0;
    h4 = (h4 + e) >>> 0; h5 = (h5 + f) >>> 0; h6 = (h6 + g) >>> 0; h7 = (h7 + h) >>> 0;
  }
  return [h0, h1, h2, h3, h4, h5, h6, h7].map((x) => x.toString(16).padStart(8, "0")).join("");
}
`

func renderJSMModule(wgslSHA256 string, programs []compiledProgram) ([]byte, error) {
	var b strings.Builder
	b.WriteString("// Code generated by internal/gen/wgsl2glsl (naga 29.0.3); DO NOT EDIT.\n")
	b.WriteString("// Zero static external imports.\n")
	b.WriteString("// 5A-2 contract:\n")
	b.WriteString("// 1. Default Framebuffer (Canvas): u_fb_flip = (-1.0, fbHeight); Offscreen FBO: u_fb_flip = (1.0, 0.0).\n")
	b.WriteString("// 2. FBO Y-flip reverses triangle winding; keep gl.disable(gl.CULL_FACE).\n")
	b.WriteString("// 3. unfilterable: true textures (RGBA32F mask_tex, R8 tex) require NEAREST + CLAMP_TO_EDGE.\n\n")
	fmt.Fprintf(&b, "export const EXPECTED_WGSL_SHA256 = %q;\n\n", wgslSHA256)
	b.WriteString(sha256JSImpl)
	b.WriteString("\nexport const PROGRAMS = Object.freeze({\n")
	for i := range programs {
		p := &programs[i]
		var buf bytes.Buffer
		enc := json.NewEncoder(&buf)
		enc.SetEscapeHTML(false)
		enc.SetIndent("  ", "  ")
		if err := enc.Encode(p); err != nil {
			return nil, fmt.Errorf("marshal program %s: %w", p.Key, err)
		}
		fmt.Fprintf(&b, "  %q: deepFreeze(%s),\n", p.Key, strings.TrimSuffix(buf.String(), "\n"))
	}
	b.WriteString("});\n\n")
	b.WriteString("function deepFreeze(value) {\n")
	b.WriteString("  if (value && typeof value === \"object\") {\n")
	b.WriteString("    Object.freeze(value);\n")
	b.WriteString("    for (const v of Object.values(value)) {\n")
	b.WriteString("      deepFreeze(v);\n")
	b.WriteString("    }\n")
	b.WriteString("  }\n")
	b.WriteString("  return value;\n")
	b.WriteString("}\n")
	return []byte(b.String()), nil
}

func renderGoFile(wgslSHA256, jsSHA256 string) ([]byte, error) {
	raw := fmt.Sprintf(`// Code generated by internal/gen/wgsl2glsl (naga 29.0.3); DO NOT EDIT.

package browser

import _ "embed"

// WebGL2ShadersJS holds the generated ES module containing GLSL ES 3.00 shaders,
// pipeline reflection metadata, and a pure-JS FIPS 180-4 SHA-256 helper.
//
//go:embed js/webgl2_shaders_gen.mjs
var WebGL2ShadersJS string

const (
	// ExpectedWGSLSHA256 is the exact SHA-256 digest of internal/gpu's WGSL
	// shaderSource used to generate WebGL2ShadersJS.
	ExpectedWGSLSHA256 = %q

	// ExpectedWebGL2ShadersJSSHA256 is the exact SHA-256 digest of WebGL2ShadersJS.
	ExpectedWebGL2ShadersJSSHA256 = %q
)
`, wgslSHA256, jsSHA256)
	formatted, err := format.Source([]byte(raw))
	if err != nil {
		return nil, fmt.Errorf("format generated go file: %w", err)
	}
	return formatted, nil
}
