package main

import (
	"bytes"
	"os"
	"testing"
)

const (
	expectedCurrentWGSLSHA256 = "6fd32022ba8d97f0237a0ad7825f972105541636536e4d2805e12b456bfb2451"
	expectedCurrentMSLSHA256  = "2d5a27c38e9a22864c86acedfac7c9b4de3239ec9c1212e6891c632c98d49c41"
)

// TestGeneratedMetalAssetsInSyncPureGo verifies digests, MSL 2.3 header,
// 13-entry completeness, Metal slot mapping (including zero buffer(1)
// collision), corner() table length, and exact shader_digest.go equality
// without invoking Rust/cargo.
func TestGeneratedMetalAssetsInSyncPureGo(t *testing.T) {
	root, err := os.OpenRoot("../../..")
	if err != nil {
		t.Fatalf("open repo root: %v", err)
	}
	defer func() { _ = root.Close() }()

	if err := verifyDigestsAndMetadata(root); err != nil {
		t.Fatalf("verifyDigestsAndMetadata failed: %v", err)
	}

	gotDigest, err := root.ReadFile(outDigestRel)
	if err != nil {
		t.Fatalf("read %s: %v", outDigestRel, err)
	}
	diskWGSL, diskMSL, err := parseGeneratedDigestFile(gotDigest)
	if err != nil {
		t.Fatalf("parse digest file: %v", err)
	}
	if diskWGSL != expectedCurrentWGSLSHA256 {
		t.Fatalf("ExpectedWGSLSHA256 = %s, want %s", diskWGSL, expectedCurrentWGSLSHA256)
	}
	if diskMSL != expectedCurrentMSLSHA256 {
		t.Fatalf("ExpectedMSLSHA256 = %s, want %s", diskMSL, expectedCurrentMSLSHA256)
	}
}

// TestNagaRegenerateDeterministicAndInSync is opt-in (AMBI_NAGA_TESTS=1 or
// AMBI_WGSL2METAL_DRIVER_BIN set). When opted in, missing cargo or offline
// naga 29.0.3 cache fails closed via t.Fatalf.
func TestNagaRegenerateDeterministicAndInSync(t *testing.T) {
	if os.Getenv("AMBI_NAGA_TESTS") != "1" && os.Getenv("AMBI_WGSL2METAL_DRIVER_BIN") == "" {
		t.Skip("set AMBI_NAGA_TESTS=1 to run offline naga MSL 2.3 regeneration check")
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
	if first.mslSHA256 != expectedCurrentMSLSHA256 {
		t.Fatalf("MSL SHA-256 = %s, want %s", first.mslSHA256, expectedCurrentMSLSHA256)
	}
	if !bytes.Equal(first.mslBytes, second.mslBytes) {
		t.Fatal("non-deterministic shader_ambi.metal output across runs")
	}
	if !bytes.Equal(first.digestBytes, second.digestBytes) {
		t.Fatal("non-deterministic shader_digest.go output across runs")
	}
	if err := verifyAssets(root, first); err != nil {
		t.Fatalf("committed assets out of sync: %v", err)
	}
}
