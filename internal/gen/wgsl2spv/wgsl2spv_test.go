package main

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
)

func makeMinimalValidSPIRV(caps ...uint32) []uint32 {
	if len(caps) == 0 {
		caps = []uint32{spvCapShader}
	}
	words := []uint32{spvMagicNumber, spvVersion15, 0, 1, 0}
	for _, c := range caps {
		words = append(words, (2<<16)|spvOpCapability, c)
	}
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
		mods[i] = spvModule{Stage: e.stage, Entry: e.entry, Words: makeMinimalValidSPIRV(spvCapShader)}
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
				words:   []uint32{0xdeadbeef, spvVersion15, 0, 1, 0, (2 << 16) | spvOpCapability, spvCapShader},
				wantErr: "invalid SPIR-V magic",
			},
			{
				name:    "bad_version",
				words:   []uint32{spvMagicNumber, 0x00010300, 0, 1, 0, (2 << 16) | spvOpCapability, spvCapShader},
				wantErr: "invalid SPIR-V version",
			},
			{
				name:    "zero_bound",
				words:   []uint32{spvMagicNumber, spvVersion15, 0, 0, 0, (2 << 16) | spvOpCapability, spvCapShader},
				wantErr: "bound must be non-zero",
			},
			{
				name:    "nonzero_reserved",
				words:   []uint32{spvMagicNumber, spvVersion15, 0, 1, 1, (2 << 16) | spvOpCapability, spvCapShader},
				wantErr: "reserved word must be 0",
			},
			{
				name:    "zero_word_count",
				words:   []uint32{spvMagicNumber, spvVersion15, 0, 1, 0, 0},
				wantErr: "invalid instruction wordCount",
			},
			{
				name:    "truncated_instruction",
				words:   []uint32{spvMagicNumber, spvVersion15, 0, 1, 0, (3 << 16) | spvOpCapability, spvCapShader},
				wantErr: "invalid instruction wordCount",
			},
			{
				name:    "op_extension_forbidden",
				words:   []uint32{spvMagicNumber, spvVersion15, 0, 1, 0, (2 << 16) | spvOpCapability, spvCapShader, (2 << 16) | spvOpExtension, 0},
				wantErr: "unexpected OpExtension",
			},
			{
				name:    "op_capability_bad_word_count",
				words:   []uint32{spvMagicNumber, spvVersion15, 0, 1, 0, (3 << 16) | spvOpCapability, spvCapShader, 0},
				wantErr: "must have wordCount=2",
			},
			{
				name:    "disallowed_capability",
				words:   makeMinimalValidSPIRV(spvCapShader, 39), // Int8
				wantErr: "disallowed OpCapability 39",
			},
			{
				name:    "missing_shader_capability",
				words:   makeMinimalValidSPIRV(spvCapImageQuery),
				wantErr: "missing required OpCapability Shader(1)",
			},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				err := validateSPIRVWords(stageFragment, "fs_quad", tc.words)
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("validateSPIRVWords(%s) = %v, want substring %q", tc.name, err, tc.wantErr)
				}
			})
		}
		if err := validateSPIRVWords(stageFragment, "fs_layer", makeMinimalValidSPIRV(spvCapShader, spvCapImageQuery)); err != nil {
			t.Fatalf("valid Shader+ImageQuery rejected: %v", err)
		}
	})

	t.Run("module_set_errors", func(t *testing.T) {
		want := []stageEntry{{stage: stageFragment, entry: "fs_a"}, {stage: stageVertex, entry: "vs_a"}}
		if _, err := validateModuleSet(want, nil); err == nil || !strings.Contains(err.Error(), "got 0 SPIR-V modules, want 2") {
			t.Fatalf("count mismatch err = %v", err)
		}
		dup := []spvModule{
			{Stage: stageFragment, Entry: "fs_a", Words: makeMinimalValidSPIRV()},
			{Stage: stageFragment, Entry: "fs_a", Words: makeMinimalValidSPIRV()},
		}
		if _, err := validateModuleSet(want, dup); err == nil || !strings.Contains(err.Error(), "duplicate SPIR-V module") {
			t.Fatalf("duplicate err = %v", err)
		}
		unexpected := []spvModule{
			{Stage: stageFragment, Entry: "fs_a", Words: makeMinimalValidSPIRV()},
			{Stage: stageFragment, Entry: "fs_other", Words: makeMinimalValidSPIRV()},
		}
		if _, err := validateModuleSet(want, unexpected); err == nil || !strings.Contains(err.Error(), "unexpected SPIR-V module") {
			t.Fatalf("unexpected err = %v", err)
		}
	})

	t.Run("digest_and_file_drift_errors", func(t *testing.T) {
		tmp := makeFakeRepoRoot(t)
		// Flip one byte in shaderSource to break ExpectedWGSLSHA256.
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

		// Restore pipeline.go and flip ExpectedSPIRVSHA256 in shader_digest_gen.go.
		if err := os.WriteFile(pipePath, pipeData, 0o644); err != nil {
			t.Fatal(err)
		}
		digestPath := filepath.Join(tmp, outDigestRel)
		digestData, err := os.ReadFile(digestPath)
		if err != nil {
			t.Fatal(err)
		}
		// Keep length valid by rewriting the first character cleanly.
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

		// Restore digest and tamper with formatting/comment inside shaders_spv_linux_gen.go.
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

		// naga_driver failure during -check -naga.
		failNaga := toolRunner{
			runNaga: func(context.Context, string, string, []bindingPair, []stageEntry) ([]spvModule, error) {
				return nil, errors.New("fake naga exit 1")
			},
			runSpirvVal: func(context.Context, spvModule) error { return nil },
		}
		if err := runWithOptions(tmp, true, false, true, failNaga); err == nil || !strings.Contains(err.Error(), "fake naga exit 1") {
			t.Fatalf("expected naga failure, got %v", err)
		}

		// spirv-val failure during -check -spirv-val.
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

		// spirv-val failure during generate/assembleAssets.
		if err := runWithOptions(tmp, false, false, true, failVal); err == nil || !strings.Contains(err.Error(), "fake spirv-val failed") {
			t.Fatalf("expected generate spirv-val failure, got %v", err)
		}

		// Successful fake generate writes files, then -check -naga detects mismatch against disk.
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

		// Use the current test binary as a fake executable that exits non-zero.
		// TestMain isn't overridden so passing unknown flag -bogus guarantees exit status 2.
		dir := t.TempDir()
		badScript := filepath.Join(dir, "fail.sh")
		if err := os.WriteFile(badScript, []byte("#!/bin/sh\necho boom >&2\nexit 1\n"), 0o755); err != nil {
			t.Fatal(err)
		}
		badJSONScript := filepath.Join(dir, "badjson.sh")
		if err := os.WriteFile(badJSONScript, []byte("#!/bin/sh\nprintf '{not json'\n"), 0o755); err != nil {
			t.Fatal(err)
		}

		t.Setenv("AMBI_WGSL2SPV_DRIVER_BIN", badScript)
		if _, err := runNagaDriver(t.Context(), "unused", "", []bindingPair{{0, 0}}, []stageEntry{{stage: stageFragment, entry: "fs_quad"}}); err == nil || !strings.Contains(err.Error(), "boom") {
			t.Fatalf("expected non-zero driver error, got %v", err)
		}
		t.Setenv("AMBI_WGSL2SPV_DRIVER_BIN", badJSONScript)
		if _, err := runNagaDriver(t.Context(), "unused", "", []bindingPair{{0, 0}}, []stageEntry{{stage: stageFragment, entry: "fs_quad"}}); err == nil || !strings.Contains(err.Error(), "decode wgsl2spv_naga_driver JSON") {
			t.Fatalf("expected invalid JSON error, got %v", err)
		}
		t.Setenv("AMBI_SPIRV_VAL_BIN", badScript)
		if err := runSpirvVal(t.Context(), spvModule{Stage: stageFragment, Entry: "fs_quad", Words: makeMinimalValidSPIRV()}); err == nil || !strings.Contains(err.Error(), "boom") {
			t.Fatalf("expected non-zero spirv-val error, got %v", err)
		}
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
	// "fragment:z" must sort before "vertex:a" in UTF-8/ASCII ascending order.
	m1 := spvModule{Stage: stageVertex, Entry: "a", Words: makeMinimalValidSPIRV(spvCapShader)}
	m2 := spvModule{Stage: stageFragment, Entry: "z", Words: makeMinimalValidSPIRV(spvCapShader, spvCapImageQuery)}
	if h1, h2 := canonicalSPIRVSHA256([]spvModule{m1, m2}), canonicalSPIRVSHA256([]spvModule{m2, m1}); h1 != h2 {
		t.Fatalf("canonicalSPIRVSHA256 order-dependent: %s != %s", h1, h2)
	}
	m3 := spvModule{Stage: stageFragment, Entry: "z", Words: makeMinimalValidSPIRV(spvCapShader)}
	if canonicalSPIRVSHA256([]spvModule{m1, m2}) == canonicalSPIRVSHA256([]spvModule{m1, m3}) {
		t.Fatal("canonicalSPIRVSHA256 did not change when SPIR-V payload changed")
	}
}
