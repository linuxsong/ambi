package main

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
)

const testHelperEnv = "AMBI_WGSL2SPV_TEST_HELPER"

func TestMain(m *testing.M) {
	switch os.Getenv(testHelperEnv) {
	case "fail":
		_, _ = fmt.Fprintln(os.Stderr, "boom")
		os.Exit(1)
	case "badjson":
		_, _ = fmt.Fprint(os.Stdout, "{not json")
		os.Exit(0)
	}
	os.Exit(m.Run())
}

func encodeSPIRVLiteralString(s string) []uint32 {
	raw := append([]byte(s), 0)
	for len(raw)%4 != 0 {
		raw = append(raw, 0)
	}
	words := make([]uint32, len(raw)/4)
	for i := range words {
		words[i] = binary.LittleEndian.Uint32(raw[i*4:])
	}
	return words
}

func makeEntryPointIns(stage, entry string, fnID uint32) []uint32 {
	model := spvExecModelFragment
	if stage == stageVertex {
		model = spvExecModelVertex
	}
	ops := make([]uint32, 0, 2+len(entry)/4+1)
	ops = append(ops, model, fnID)
	ops = append(ops, encodeSPIRVLiteralString(entry)...)
	return spvIns(spvOpEntryPoint, ops...)
}

func makeMinimalValidSPIRV(stage, entry string, caps ...uint32) []uint32 {
	if len(caps) == 0 {
		caps = []uint32{spvCapShader}
	}
	words := []uint32{spvMagicNumber, spvVersion15, 0, 10, 0}
	for _, c := range caps {
		words = append(words, (2<<16)|spvOpCapability, c)
	}
	words = append(words, makeEntryPointIns(stage, entry, 1)...)
	return words
}

func makeFakeRepoRoot(t *testing.T) string {
	t.Helper()
	tmp := t.TempDir()
	root, err := os.OpenRoot("../../..")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = root.Close() }()
	for _, rel := range []string{"internal/gpu/pipeline.go", outDigestRel, outSPVRel} {
		data, err := root.ReadFile(rel)
		if err != nil {
			t.Fatal(err)
		}
		dst := filepath.Join(tmp, rel)
		if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(dst, data, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return tmp
}

func makeValidModulesForRepo(t *testing.T, rootDir string) (*extractedRepo, []spvModule) {
	t.Helper()
	root, err := os.OpenRoot(rootDir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = root.Close() }()
	repo, err := extractFromFS(root.FS())
	if err != nil {
		t.Fatal(err)
	}
	mods := make([]spvModule, len(repo.entries))
	for i, e := range repo.entries {
		mods[i] = spvModule{Stage: e.stage, Entry: e.entry, Words: makeMinimalValidSPIRV(e.stage, e.entry, spvCapShader)}
	}
	return repo, mods
}

func TestWGSL2SPVErrorPaths(t *testing.T) {
	t.Run("extract_errors", func(t *testing.T) {
		if _, err := extractFromSource([]byte("package gpu\n")); err == nil || !strings.Contains(err.Error(), "shaderSource") {
			t.Fatalf("missing shaderSource err = %v", err)
		}
		if _, err := extractFromSource([]byte("package gpu\nconst shaderSource = ``\n")); err == nil || !strings.Contains(err.Error(), "ensureLayouts") {
			t.Fatalf("missing ensureLayouts err = %v", err)
		}
		badCount := `package gpu
const shaderSource = ` + "``" + `
func (c *Context) ensureLayouts() error {
	g0, err = createBGL(webgpu.BindGroupLayoutDescriptor{
		Label: "group0",
		EntryCount: 2,
		Entries: [4]webgpu.BindGroupLayoutEntry{
			{Binding: 0, Visibility: webgpu.ShaderStageVertex, Buffer: webgpu.BufferBindingUniform},
		},
	})
	return nil
}`
		if _, err := extractFromSource([]byte(badCount)); err == nil || !strings.Contains(err.Error(), "EntryCount=2 != len(Entries)=1") {
			t.Fatalf("EntryCount mismatch err = %v", err)
		}
		fewEntries := `package gpu
const shaderSource = ` + "``" + `
func (c *Context) ensureLayouts() error {
	g0, err = createBGL(webgpu.BindGroupLayoutDescriptor{
		Label: "group0", EntryCount: 1,
		Entries: [4]webgpu.BindGroupLayoutEntry{{Binding: 0, Visibility: webgpu.ShaderStageVertex}},
	})
	l0, err = createPL(webgpu.PipelineLayoutDescriptor{
		Label: "layout0", BindGroupLayoutCount: 1,
		BindGroupLayouts: [2]webgpu.BindGroupLayout{g0},
	})
	c.layout0 = l0
	return nil
}
func (c *Context) pipelines(format webgpu.TextureFormat) (*pipelineSet, error) {
	p.quad = c.createPipeline(format, "vs_quad", "fs_quad", quadStride, false, c.layout0)
	return p, nil
}
func (c *Context) atlasPipeline() (webgpu.RenderPipeline, error) {
	return c.createPipeline(format, "vs_glyph", "fs_atlas", glyphStride, false, c.layout0), nil
}`
		if _, err := extractFromSource([]byte(fewEntries)); err == nil || !strings.Contains(err.Error(), "want 6 + 7 = 13") {
			t.Fatalf("missing entries err = %v", err)
		}
	})

	t.Run("spirv_word_stream_validation", func(t *testing.T) {
		badPadWord := binary.LittleEndian.Uint32([]byte{'a', 0, 0x7f, 0})
		badUTF8Word := binary.LittleEndian.Uint32([]byte{0xff, 0xfe, 0, 0})
		unterminatedWord := binary.LittleEndian.Uint32([]byte{'a', 'b', 'c', 'd'})

		cases := []struct {
			name    string
			stage   string
			entry   string
			words   []uint32
			wantErr string
		}{
			{
				name:    "too_short",
				stage:   stageFragment,
				entry:   "fs_quad",
				words:   []uint32{spvMagicNumber, spvVersion15, 0, 1},
				wantErr: "too short",
			},
			{
				name:    "bad_magic",
				stage:   stageFragment,
				entry:   "fs_quad",
				words:   []uint32{0xdeadbeef, spvVersion15, 0, 1, 0, (2 << 16) | spvOpCapability, spvCapShader},
				wantErr: "invalid SPIR-V magic",
			},
			{
				name:    "bad_version",
				stage:   stageFragment,
				entry:   "fs_quad",
				words:   []uint32{spvMagicNumber, 0x00010300, 0, 1, 0, (2 << 16) | spvOpCapability, spvCapShader},
				wantErr: "invalid SPIR-V version",
			},
			{
				name:    "zero_bound",
				stage:   stageFragment,
				entry:   "fs_quad",
				words:   []uint32{spvMagicNumber, spvVersion15, 0, 0, 0, (2 << 16) | spvOpCapability, spvCapShader},
				wantErr: "bound must be non-zero",
			},
			{
				name:    "nonzero_reserved",
				stage:   stageFragment,
				entry:   "fs_quad",
				words:   []uint32{spvMagicNumber, spvVersion15, 0, 1, 1, (2 << 16) | spvOpCapability, spvCapShader},
				wantErr: "reserved word must be 0",
			},
			{
				name:    "zero_word_count",
				stage:   stageFragment,
				entry:   "fs_quad",
				words:   []uint32{spvMagicNumber, spvVersion15, 0, 1, 0, 0},
				wantErr: "invalid instruction wordCount",
			},
			{
				name:    "truncated_instruction",
				stage:   stageFragment,
				entry:   "fs_quad",
				words:   []uint32{spvMagicNumber, spvVersion15, 0, 1, 0, (3 << 16) | spvOpCapability, spvCapShader},
				wantErr: "invalid instruction wordCount",
			},
			{
				name:    "op_extension_forbidden",
				stage:   stageFragment,
				entry:   "fs_quad",
				words:   []uint32{spvMagicNumber, spvVersion15, 0, 1, 0, (2 << 16) | spvOpCapability, spvCapShader, (2 << 16) | spvOpExtension, 0},
				wantErr: "unexpected OpExtension",
			},
			{
				name:    "op_capability_bad_word_count",
				stage:   stageFragment,
				entry:   "fs_quad",
				words:   []uint32{spvMagicNumber, spvVersion15, 0, 1, 0, (3 << 16) | spvOpCapability, spvCapShader, 0},
				wantErr: "must have wordCount=2",
			},
			{
				name:    "disallowed_capability",
				stage:   stageFragment,
				entry:   "fs_quad",
				words:   makeMinimalValidSPIRV(stageFragment, "fs_quad", spvCapShader, 39),
				wantErr: "disallowed OpCapability 39",
			},
			{
				name:    "missing_shader_capability",
				stage:   stageFragment,
				entry:   "fs_quad",
				words:   makeMinimalValidSPIRV(stageFragment, "fs_quad", spvCapImageQuery),
				wantErr: "missing required OpCapability Shader(1)",
			},
			{
				name:    "missing_entry_point",
				stage:   stageFragment,
				entry:   "fs_quad",
				words:   []uint32{spvMagicNumber, spvVersion15, 0, 10, 0, (2 << 16) | spvOpCapability, spvCapShader},
				wantErr: "expected exactly 1 OpEntryPoint, got 0",
			},
			{
				name:  "multiple_entry_points",
				stage: stageFragment,
				entry: "fs_quad",
				words: append(
					makeMinimalValidSPIRV(stageFragment, "fs_quad", spvCapShader),
					makeEntryPointIns(stageFragment, "fs_quad", 2)...,
				),
				wantErr: "expected exactly 1 OpEntryPoint, got 2",
			},
			{
				name:    "entry_point_short_arity",
				stage:   stageFragment,
				entry:   "fs_quad",
				words:   []uint32{spvMagicNumber, spvVersion15, 0, 10, 0, (2 << 16) | spvOpCapability, spvCapShader, (3 << 16) | spvOpEntryPoint, spvExecModelFragment, 1},
				wantErr: "OpEntryPoint must have wordCount>=4",
			},
			{
				name:    "entry_point_unsupported_stage",
				stage:   "compute",
				entry:   "cs_main",
				words:   makeMinimalValidSPIRV(stageFragment, "cs_main", spvCapShader),
				wantErr: "unsupported shader stage",
			},
			{
				name:    "entry_point_stage_mismatch",
				stage:   stageVertex,
				entry:   "vs_quad",
				words:   makeMinimalValidSPIRV(stageFragment, "vs_quad", spvCapShader),
				wantErr: "execution model 4 != want 0",
			},
			{
				name:    "entry_point_bad_func_id",
				stage:   stageFragment,
				entry:   "fs_quad",
				words:   append([]uint32{spvMagicNumber, spvVersion15, 0, 10, 0, (2 << 16) | spvOpCapability, spvCapShader}, makeEntryPointIns(stageFragment, "fs_quad", 10)...),
				wantErr: "id 10 out of range",
			},
			{
				name:    "entry_point_name_mismatch",
				stage:   stageFragment,
				entry:   "fs_quad",
				words:   makeMinimalValidSPIRV(stageFragment, "fs_other", spvCapShader),
				wantErr: `OpEntryPoint name "fs_other" != want "fs_quad"`,
			},
			{
				name:    "entry_point_unterminated_name",
				stage:   stageFragment,
				entry:   "fs_quad",
				words:   []uint32{spvMagicNumber, spvVersion15, 0, 10, 0, (2 << 16) | spvOpCapability, spvCapShader, (4 << 16) | spvOpEntryPoint, spvExecModelFragment, 1, unterminatedWord},
				wantErr: "unterminated literal string",
			},
			{
				name:    "entry_point_nonzero_padding",
				stage:   stageFragment,
				entry:   "a",
				words:   []uint32{spvMagicNumber, spvVersion15, 0, 10, 0, (2 << 16) | spvOpCapability, spvCapShader, (4 << 16) | spvOpEntryPoint, spvExecModelFragment, 1, badPadWord},
				wantErr: "non-zero padding byte",
			},
			{
				name:    "entry_point_invalid_utf8",
				stage:   stageFragment,
				entry:   "a",
				words:   []uint32{spvMagicNumber, spvVersion15, 0, 10, 0, (2 << 16) | spvOpCapability, spvCapShader, (4 << 16) | spvOpEntryPoint, spvExecModelFragment, 1, badUTF8Word},
				wantErr: "invalid UTF-8",
			},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				err := validateSPIRVWords(tc.stage, tc.entry, tc.words)
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("validateSPIRVWords(%s) = %v, want substring %q", tc.name, err, tc.wantErr)
				}
			})
		}
		if err := validateSPIRVWords(stageFragment, "fs_layer", makeMinimalValidSPIRV(stageFragment, "fs_layer", spvCapShader, spvCapImageQuery)); err != nil {
			t.Fatalf("valid Shader+ImageQuery rejected: %v", err)
		}
		// Interface IDs following the NUL-terminated name word must be allowed.
		withIfaces := append(makeMinimalValidSPIRV(stageVertex, "vs_a", spvCapShader), 0)
		withIfaces[7] = (uint32(len(withIfaces)-7) << 16) | spvOpEntryPoint
		withIfaces[len(withIfaces)-1] = 2
		if err := validateSPIRVWords(stageVertex, "vs_a", withIfaces); err != nil {
			t.Fatalf("valid OpEntryPoint with interface operand rejected: %v", err)
		}
	})

	t.Run("module_set_errors", func(t *testing.T) {
		want := []stageEntry{{stage: stageFragment, entry: "fs_a"}, {stage: stageVertex, entry: "vs_a"}}
		if _, err := validateModuleSet(want, nil); err == nil || !strings.Contains(err.Error(), "got 0 SPIR-V modules, want 2") {
			t.Fatalf("count mismatch err = %v", err)
		}
		dup := []spvModule{
			{Stage: stageFragment, Entry: "fs_a", Words: makeMinimalValidSPIRV(stageFragment, "fs_a")},
			{Stage: stageFragment, Entry: "fs_a", Words: makeMinimalValidSPIRV(stageFragment, "fs_a")},
		}
		if _, err := validateModuleSet(want, dup); err == nil || !strings.Contains(err.Error(), "duplicate SPIR-V module") {
			t.Fatalf("duplicate err = %v", err)
		}
		unexpected := []spvModule{
			{Stage: stageFragment, Entry: "fs_a", Words: makeMinimalValidSPIRV(stageFragment, "fs_a")},
			{Stage: stageFragment, Entry: "fs_other", Words: makeMinimalValidSPIRV(stageFragment, "fs_other")},
		}
		if _, err := validateModuleSet(want, unexpected); err == nil || !strings.Contains(err.Error(), "unexpected SPIR-V module") {
			t.Fatalf("unexpected err = %v", err)
		}
	})

	t.Run("invalid_flag_combinations", func(t *testing.T) {
		if err := runWithOptions(".", false, true, false, defaultToolRunner()); err == nil || !strings.Contains(err.Error(), "require -check") {
			t.Fatalf("expected -spirv-val without -check error, got %v", err)
		}
		if err := runWithOptions(".", false, false, true, defaultToolRunner()); err == nil || !strings.Contains(err.Error(), "require -check") {
			t.Fatalf("expected -naga without -check error, got %v", err)
		}
	})

	t.Run("digest_and_file_drift_errors", func(t *testing.T) {
		tmp := makeFakeRepoRoot(t)
		pipePath := filepath.Join(tmp, "internal", "gpu", "pipeline.go")
		pipeData, err := os.ReadFile(pipePath)
		if err != nil {
			t.Fatal(err)
		}
		mutated := strings.Replace(string(pipeData), "const NEAR_PLANE: f32 = 0.001;", "const NEAR_PLANE: f32 = 0.002;", 1)
		if mutated == string(pipeData) {
			t.Fatal("failed to mutate NEAR_PLANE")
		}
		if err := os.WriteFile(pipePath, []byte(mutated), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := runWithOptions(tmp, true, false, false, defaultToolRunner()); err == nil || !strings.Contains(err.Error(), "ExpectedWGSLSHA256") {
			t.Fatalf("expected WGSL digest mismatch, got %v", err)
		}

		if err := os.WriteFile(pipePath, pipeData, 0o644); err != nil {
			t.Fatal(err)
		}
		digestPath := filepath.Join(tmp, outDigestRel)
		digestData, err := os.ReadFile(digestPath)
		if err != nil {
			t.Fatal(err)
		}
		const marker = "ExpectedSPIRVSHA256 = \""
		idx := bytes.Index(digestData, []byte(marker))
		if idx < 0 {
			t.Fatal("ExpectedSPIRVSHA256 marker missing")
		}
		pos := idx + len(marker)
		repl := "0"
		if digestData[pos] == '0' {
			repl = "1"
		}
		mutDigest := string(digestData[:pos]) + repl + string(digestData[pos+1:])
		if err := os.WriteFile(digestPath, []byte(mutDigest), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := runWithOptions(tmp, true, false, false, defaultToolRunner()); err == nil || !strings.Contains(err.Error(), "ExpectedSPIRVSHA256") {
			t.Fatalf("expected SPIR-V digest mismatch, got %v", err)
		}

		if err := os.WriteFile(digestPath, digestData, 0o644); err != nil {
			t.Fatal(err)
		}
		spvPath := filepath.Join(tmp, outSPVRel)
		spvData, err := os.ReadFile(spvPath)
		if err != nil {
			t.Fatal(err)
		}
		mutSPV := string(spvData) + "\n// tampered\n"
		if err := os.WriteFile(spvPath, []byte(mutSPV), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := runWithOptions(tmp, true, false, false, defaultToolRunner()); err == nil || !strings.Contains(err.Error(), "is out of date") {
			t.Fatalf("expected full-file bytes.Equal mismatch, got %v", err)
		}
	})

	t.Run("injected_runner_failures", func(t *testing.T) {
		tmp := makeFakeRepoRoot(t)
		_, validMods := makeValidModulesForRepo(t, tmp)

		failNaga := toolRunner{
			runNaga: func(context.Context, string, string, []bindingPair, []stageEntry) ([]spvModule, error) {
				return nil, errors.New("fake naga exit 1")
			},
			runSpirvVal: func(context.Context, spvModule) error { return nil },
		}
		if err := runWithOptions(tmp, true, false, true, failNaga); err == nil || !strings.Contains(err.Error(), "fake naga exit 1") {
			t.Fatalf("expected naga failure, got %v", err)
		}

		failVal := toolRunner{
			runNaga: func(context.Context, string, string, []bindingPair, []stageEntry) ([]spvModule, error) {
				return validMods, nil
			},
			runSpirvVal: func(_ context.Context, mod spvModule) error {
				return errors.New("fake spirv-val failed: " + mod.canonicalKey())
			},
		}
		if err := runWithOptions(tmp, true, true, false, failVal); err == nil || !strings.Contains(err.Error(), "fake spirv-val failed") {
			t.Fatalf("expected spirv-val failure, got %v", err)
		}

		if err := runWithOptions(tmp, false, false, false, failVal); err == nil || !strings.Contains(err.Error(), "fake spirv-val failed") {
			t.Fatalf("expected generate spirv-val failure, got %v", err)
		}

		okFake := toolRunner{
			runNaga: func(context.Context, string, string, []bindingPair, []stageEntry) ([]spvModule, error) {
				return validMods, nil
			},
			runSpirvVal: func(context.Context, spvModule) error { return nil },
		}
		if err := runWithOptions(tmp, true, false, true, okFake); err == nil || !strings.Contains(err.Error(), "is out of date") {
			t.Fatalf("expected verifyAssets mismatch, got %v", err)
		}
	})

	t.Run("real_subprocess_bad_driver_and_bad_spirv_val", func(t *testing.T) {
		if runtime.GOOS == "js" {
			if _, err := findNagaDriver("unused"); err == nil || !strings.Contains(err.Error(), "unavailable on js/wasm") {
				t.Fatalf("expected js/wasm error from findNagaDriver, got %v", err)
			}
			if _, err := findCargoBin(); err == nil || !strings.Contains(err.Error(), "unavailable on js/wasm") {
				t.Fatalf("expected js/wasm error from findCargoBin, got %v", err)
			}
			if _, err := findSpirvVal(); err == nil || !strings.Contains(err.Error(), "unavailable on js/wasm") {
				t.Fatalf("expected js/wasm error from findSpirvVal, got %v", err)
			}
			return
		}

		exe, err := os.Executable()
		if err != nil {
			t.Fatalf("os.Executable failed: %v", err)
		}
		dir := t.TempDir()

		t.Setenv(testHelperEnv, "fail")
		t.Setenv("AMBI_WGSL2SPV_DRIVER_BIN", exe)
		if _, err := runNagaDriver(t.Context(), "unused", "", []bindingPair{{0, 0}}, []stageEntry{{stage: stageFragment, entry: "fs_quad"}}); err == nil || !strings.Contains(err.Error(), "boom") {
			t.Fatalf("expected non-zero driver error, got %v", err)
		}
		t.Setenv(testHelperEnv, "badjson")
		if _, err := runNagaDriver(t.Context(), "unused", "", []bindingPair{{0, 0}}, []stageEntry{{stage: stageFragment, entry: "fs_quad"}}); err == nil || !strings.Contains(err.Error(), "decode wgsl2spv_naga_driver JSON") {
			t.Fatalf("expected invalid JSON error, got %v", err)
		}
		t.Setenv(testHelperEnv, "fail")
		t.Setenv("AMBI_SPIRV_VAL_BIN", exe)
		if err := runSpirvVal(t.Context(), spvModule{Stage: stageFragment, Entry: "fs_quad", Words: makeMinimalValidSPIRV(stageFragment, "fs_quad")}); err == nil || !strings.Contains(err.Error(), "boom") {
			t.Fatalf("expected non-zero spirv-val error, got %v", err)
		}
		t.Setenv(testHelperEnv, "")
		t.Setenv("AMBI_WGSL2SPV_DRIVER_BIN", dir)
		if _, err := findNagaDriver("unused"); err == nil {
			t.Fatal("expected directory AMBI_WGSL2SPV_DRIVER_BIN error")
		}
		t.Setenv("AMBI_SPIRV_VAL_BIN", dir)
		if _, err := findSpirvVal(); err == nil {
			t.Fatal("expected directory AMBI_SPIRV_VAL_BIN error")
		}
	})
}

func TestFindNagaDriverFlagsAndPath(t *testing.T) {
	t.Setenv("AMBI_WGSL2SPV_DRIVER_BIN", "")
	manifestPath := filepath.Join("..", "..", "..", filepath.FromSlash(nagaManifestRel))
	if runtime.GOOS == "js" {
		_, err := findNagaDriver(manifestPath)
		if err == nil || !strings.Contains(err.Error(), "unavailable on js/wasm") {
			t.Fatalf("expected js/wasm unavailable error, got %v", err)
		}
	} else {
		exe, err := os.Executable()
		if err != nil {
			t.Fatalf("os.Executable failed: %v", err)
		}
		t.Setenv("AMBI_CARGO", exe)
		spec, err := findNagaDriver(manifestPath)
		if err != nil {
			t.Fatalf("findNagaDriver failed: %v", err)
		}
		if !slices.Contains(spec.args, "--offline") || !slices.Contains(spec.args, "--locked") {
			t.Fatalf("expected --offline and --locked in args, got %v", spec.args)
		}
	}
	env := prependPathEnv([]string{"Path=C:\\bin"}, "C:\\rust\\bin")
	if !strings.HasPrefix(env[0], "Path=C:\\rust\\bin"+string(os.PathListSeparator)+"C:\\bin") {
		t.Fatalf("expected case-insensitive Path merge, got %v", env)
	}
	t.Setenv("AMBI_WGSL2SPV_TARGET_DIR", "/tmp/custom-wgsl2spv-target")
	if got := defaultNagaTargetDir(); got != "/tmp/custom-wgsl2spv-target" {
		t.Fatalf("defaultNagaTargetDir = %q", got)
	}
}

func TestCanonicalSPIRVDigestOrdering(t *testing.T) {
	m1 := spvModule{Stage: stageVertex, Entry: "a", Words: makeMinimalValidSPIRV(stageVertex, "a", spvCapShader)}
	m2 := spvModule{Stage: stageFragment, Entry: "z", Words: makeMinimalValidSPIRV(stageFragment, "z", spvCapShader, spvCapImageQuery)}
	if h1, h2 := canonicalSPIRVSHA256([]spvModule{m1, m2}), canonicalSPIRVSHA256([]spvModule{m2, m1}); h1 != h2 {
		t.Fatalf("canonicalSPIRVSHA256 order-dependent: %s != %s", h1, h2)
	}
	m3 := spvModule{Stage: stageFragment, Entry: "z", Words: makeMinimalValidSPIRV(stageFragment, "z", spvCapShader)}
	if canonicalSPIRVSHA256([]spvModule{m1, m2}) == canonicalSPIRVSHA256([]spvModule{m1, m3}) {
		t.Fatal("canonicalSPIRVSHA256 did not change when SPIR-V payload changed")
	}
}
