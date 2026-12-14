package main

import (
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/linuxsong/ambi/internal/nativedeps"
)

func TestPinsMatchFetchWrappersAndLoaders(t *testing.T) {
	for _, script := range []string{
		"../../scripts/fetch-wgpu.sh",
		"../../scripts/fetch-accesskit.sh",
		"../../scripts/fetch-webview2.sh",
	} {
		data, err := os.ReadFile(script)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(data), "go run ./cmd/ambi-dependencies install") {
			t.Errorf("%s is not a thin wrapper around cmd/ambi-dependencies", script)
		}
	}

	pkg, ok := nativedeps.Lookup(nativedeps.ComponentWGPU, "darwin/arm64")
	if !ok {
		t.Fatal("missing wgpu darwin/arm64 in nativedeps")
	}
	loader, err := os.ReadFile("../../internal/gpu/wgpunative/loader.go")
	if err != nil {
		t.Fatal(err)
	}
	pin := regexp.MustCompile(`(?m)^const pinnedVersion uint32 = (0x[0-9a-f]+)\r?$`).FindSubmatch(loader)
	if len(pin) != 2 {
		t.Fatal("wgpu-native loader version pin not found")
	}
	abi, err := strconv.ParseUint(string(pin[1]), 0, 32)
	if err != nil {
		t.Fatal(err)
	}
	version := fmt.Sprintf("v%d.%d.%d.%d", byte(abi>>24), byte(abi>>16), byte(abi>>8), byte(abi))
	if version != pkg.Version {
		t.Errorf("loader pins %s, nativedeps has %s", version, pkg.Version)
	}
}

func TestBundleRejectsWrongWGPU(t *testing.T) {
	dir := t.TempDir()
	lib := filepath.Join(dir, "libwgpu_native.so")
	data := []byte("wrong wgpu library")
	if err := os.WriteFile(lib, data, 0o644); err != nil {
		t.Fatal(err)
	}
	pkg, _ := nativedeps.Lookup(nativedeps.ComponentWGPU, "linux/amd64")
	s := spec{
		Target:           "linux/amd64",
		Exe:              "demo",
		Version:          "1.0.0",
		WGPU:             lib,
		WithoutAccessKit: true,
		Out:              filepath.Join(dir, "dist"),
	}
	_, err := run(s, ".", "")
	for _, want := range []string{pkg.Version, fmt.Sprintf("%q", lib), pkg.PrimarySHA256, fmt.Sprintf("%x", sha256.Sum256(data)), "cmd/ambi-dependencies install -target linux-amd64 -components wgpu"} {
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Fatalf("run returned %v, want error containing %q", err, want)
		}
	}
	if _, err := os.Stat(s.Out); !os.IsNotExist(err) {
		t.Fatalf("output directory after digest mismatch: %v", err)
	}
}

func TestBundleRejectsWrongAccessKitAndWebView2(t *testing.T) {
	dir := t.TempDir()
	// Supply valid-sized fake files whose SHA-256 fails on the second staged dep.
	// Using a wrong AccessKit directly verifies digest check on darwin/arm64 and linux/amd64.
	for _, tc := range []struct {
		target string
		id     string
	}{
		{"darwin/arm64", "com.example.demo"},
		{"linux/amd64", ""},
		{"windows/amd64", ""},
	} {
		ak := filepath.Join(dir, strings.ReplaceAll(tc.target, "/", "-")+"-ak")
		badAK := []byte("wrong accesskit")
		if err := os.WriteFile(ak, badAK, 0o644); err != nil {
			t.Fatal(err)
		}
		if _, err := stagePinnedDependency(nativedeps.ComponentAccessKit, tc.target, ak, dir); err == nil ||
			!strings.Contains(err.Error(), "SHA-256 mismatch") ||
			!strings.Contains(err.Error(), "cmd/ambi-dependencies install") {
			t.Fatalf("%s: expected SHA-256 mismatch error, got %v", tc.target, err)
		}
	}
	wv := filepath.Join(dir, "WebView2Loader.dll")
	if err := os.WriteFile(wv, []byte("wrong webview2"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := stagePinnedDependency(nativedeps.ComponentWebView2, "windows/amd64", wv, dir); err == nil ||
		!strings.Contains(err.Error(), "SHA-256 mismatch") ||
		!strings.Contains(err.Error(), "cmd/ambi-dependencies install") {
		t.Fatalf("webview2: expected SHA-256 mismatch error, got %v", err)
	}
}
