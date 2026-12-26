package main

import (
	"bytes"
	"os"
	"testing"
)

const expectedCurrentWGSLSHA256 = "7f0acc09d9926d4d523c44ee2a547bb4a6f4f867ed240b48084a2d8174f964ea"

// TestGeneratedSPIRVAssetsInSync verifies digests, 13-entry completeness,
// SPIR-V header/instruction invariants, OpCapability allowlist, and exact
// rendered file equality without invoking Rust/cargo or spirv-val.
func TestGeneratedSPIRVAssetsInSync(t *testing.T) {
	root, err := os.OpenRoot("../../..")
	if err != nil {
		t.Fatalf("open repo root: %v", err)
	}
	defer func() { _ = root.Close() }()

	modules, err := verifyDigestsAndMetadata(root)
	if err != nil {
		t.Fatalf("verifyDigestsAndMetadata failed: %v", err)
	}
	if len(modules) != wantTotalEntryCount {
		t.Fatalf("got %d SPIR-V modules, want %d", len(modules), wantTotalEntryCount)
	}

	gotDigest, err := root.ReadFile(outDigestRel)
	if err != nil {
		t.Fatalf("read %s: %v", outDigestRel, err)
	}
	diskWGSL, _, err := parseGeneratedDigestFile(gotDigest)
	if err != nil {
		t.Fatalf("parse digest file: %v", err)
	}
	if diskWGSL != expectedCurrentWGSLSHA256 {
		t.Fatalf("ExpectedWGSLSHA256 = %s, want %s", diskWGSL, expectedCurrentWGSLSHA256)
	}

	// Verify modules are strictly ordered by "<stage>:<entry>" ascending
	// ("fragment:..." before "vertex:...") and include non-first entry fs_layer.
	var foundLayer bool
	for i := 1; i < len(modules); i++ {
		if modules[i-1].canonicalKey() >= modules[i].canonicalKey() {
			t.Fatalf("modules not strictly sorted at %d: %q >= %q",
				i, modules[i-1].canonicalKey(), modules[i].canonicalKey())
		}
	}
	for _, m := range modules {
		if m.Stage == stageFragment && m.Entry == "fs_layer" {
			foundLayer = true
			if !hasSPIRVCapability(m.Words, spvCapImageQuery) {
				t.Fatalf("fragment:fs_layer expected OpCapability ImageQuery(50) for textureDimensions")
			}
		}
	}
	if !foundLayer {
		t.Fatal("missing non-first fragment entry fragment:fs_layer")
	}
}

func hasSPIRVCapability(words []uint32, target uint32) bool {
	for i := 5; i < len(words); {
		wc := int(words[i] >> 16)
		op := words[i] & 0xffff
		if wc < 1 || i+wc > len(words) {
			return false
		}
		if op == spvOpCapability && wc == 2 && words[i+1] == target {
			return true
		}
		i += wc
	}
	return false
}

// TestNagaRegenerateDeterministicAndSpirvVal is opt-in (AMBI_NAGA_TESTS=1 or
// AMBI_WGSL2SPV_DRIVER_BIN set). When opted in, missing naga_driver or
// spirv-val fails closed via t.Fatalf.
func TestNagaRegenerateDeterministicAndSpirvVal(t *testing.T) {
	if os.Getenv("AMBI_NAGA_TESTS") != "1" && os.Getenv("AMBI_WGSL2SPV_DRIVER_BIN") == "" {
		t.Skip("set AMBI_NAGA_TESTS=1 to run offline naga SPIR-V regeneration and spirv-val check")
	}
	const rootDir = "../../.."
	root, err := os.OpenRoot(rootDir)
	if err != nil {
		t.Fatalf("open repo root: %v", err)
	}
	defer func() { _ = root.Close() }()

	first, err := generate(rootDir, root.FS())
	if err != nil {
		t.Fatalf("first generate failed: %v", err)
	}
	second, err := generate(rootDir, root.FS())
	if err != nil {
		t.Fatalf("second generate failed: %v", err)
	}
	if first.wgslSHA256 != expectedCurrentWGSLSHA256 {
		t.Fatalf("WGSL SHA-256 = %s, want %s", first.wgslSHA256, expectedCurrentWGSLSHA256)
	}
	if !bytes.Equal(first.digestBytes, second.digestBytes) {
		t.Fatal("non-deterministic shader_digest_gen.go across runs")
	}
	if !bytes.Equal(first.spvBytes, second.spvBytes) {
		t.Fatal("non-deterministic shaders_spv_linux_gen.go across runs")
	}
	if err := verifyAssets(root, first); err != nil {
		t.Fatalf("committed assets out of sync: %v", err)
	}
	if len(first.modules) != wantTotalEntryCount {
		t.Fatalf("got %d SPIR-V modules, want %d", len(first.modules), wantTotalEntryCount)
	}
}
