//go:build !js

package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func writeMockTool(t *testing.T, dir, name, script string) string {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell mock script test")
	}
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, []byte("#!/bin/sh\n"+script+"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestCLIBuildAndServeEndToEnd(t *testing.T) {
	tmp := t.TempDir()
	fakeWasm := filepath.Join(tmp, "input.wasm")
	if err := os.WriteFile(fakeWasm, []byte{0x00, 0x61, 0x73, 0x6d, 0x01, 0x00, 0x00, 0x00}, 0o644); err != nil {
		t.Fatal(err)
	}
	outDir := filepath.Join(tmp, "dist")

	var stdout, stderr bytes.Buffer
	code := runCLI([]string{"build", "-wasm", fakeWasm, "-out", outDir, "-title", "Smoke"}, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("ambi-web build failed (code=%d): %s", code, stderr.String())
	}

	for _, name := range []string{
		"index.html",
		"host.mjs",
		"worker.mjs",
		"gpu_executor.mjs",
		"webgl2_executor.mjs",
		"webgl2_shaders_gen.mjs",
		"wasm_exec.js",
		"app.wasm",
	} {
		if _, err := os.Stat(filepath.Join(outDir, name)); err != nil {
			t.Fatalf("expected bundle file %s: %v", name, err)
		}
	}
	for _, absent := range []string{"app.wasm.gz", "app.wasm.br", manifestFilename} {
		if _, err := os.Stat(filepath.Join(outDir, absent)); !os.IsNotExist(err) {
			t.Fatalf("dev build must not emit %s, err=%v", absent, err)
		}
	}

	files, err := LoadBundle(outDir)
	if err != nil {
		t.Fatalf("LoadBundle failed: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	pr, pw := io.Pipe()
	errCh := make(chan error, 1)
	go func() {
		err := serveBundle(ctx, "127.0.0.1:0", files, pw)
		_ = pw.Close()
		errCh <- err
	}()

	line, err := bufio.NewReader(pr).ReadString('\n')
	if err != nil {
		t.Fatalf("failed reading AMBI_WEB_URL: %v", err)
	}
	urlStr, ok := strings.CutPrefix(strings.TrimSpace(line), "AMBI_WEB_URL=")
	if !ok || !strings.HasPrefix(urlStr, "http://127.0.0.1:") {
		t.Fatalf("unexpected URL line: %q", line)
	}

	client := &http.Client{Timeout: 5 * time.Second}
	resp, err := client.Get(urlStr + "app.wasm")
	if err != nil {
		t.Fatalf("GET app.wasm failed: %v", err)
	}
	body, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK || resp.Header.Get("Content-Type") != "application/wasm" || len(body) != 8 {
		t.Fatalf("unexpected app.wasm response: status=%d ctype=%q len=%d", resp.StatusCode, resp.Header.Get("Content-Type"), len(body))
	}

	cancel()
	if err := <-errCh; err != nil {
		t.Fatalf("serveBundle returned error: %v", err)
	}

	// Unexpected positional arguments must fail with exit code 2.
	for _, tc := range []struct {
		name string
		args []string
	}{
		{name: "build_extra_arg", args: []string{"build", "-wasm", fakeWasm, "-out", outDir, "extra"}},
		{name: "serve_extra_arg", args: []string{"serve", "-dir", outDir, "extra"}},
	} {
		stdout.Reset()
		stderr.Reset()
		if got := runCLI(tc.args, &stdout, &stderr); got != 2 || !strings.Contains(stderr.String(), "unexpected arguments") {
			t.Fatalf("%s: code=%d stderr=%q, want code=2 with unexpected arguments", tc.name, got, stderr.String())
		}
	}
}

func TestWasmOptBrotliPoliciesAndDebugFlags(t *testing.T) {
	tmp := t.TempDir()
	fakeWasm := filepath.Join(tmp, "input.wasm")
	origBytes := []byte{0x00, 0x61, 0x73, 0x6d, 0x01, 0x00, 0x00, 0x00}
	if err := os.WriteFile(fakeWasm, origBytes, 0o644); err != nil {
		t.Fatal(err)
	}

	// 1. Explicit -debug + non-off -wasm-opt must fail fast with exit code 2.
	for _, opt := range []string{"auto", "/tmp/wasm-opt"} {
		var stdout, stderr bytes.Buffer
		code := runCLI([]string{"build", "-mode=prod", "-debug", "-wasm-opt=" + opt, "-wasm", fakeWasm, "-out", filepath.Join(tmp, "dbg")}, &stdout, &stderr)
		if code != 2 || !strings.Contains(stderr.String(), "-debug cannot be combined") {
			t.Fatalf("debug + wasm-opt=%s: code=%d stderr=%q", opt, code, stderr.String())
		}
	}

	// 2. Auto fallback when neither wasm-opt nor brotli is on PATH.
	emptyBin := filepath.Join(tmp, "empty-bin")
	if err := os.MkdirAll(emptyBin, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", emptyBin+":"+os.Getenv("PATH"))
	// Call helper directly with PATH restricted exclusively to emptyBin.
	origPath := os.Getenv("PATH")
	t.Setenv("PATH", emptyBin)
	var warn bytes.Buffer
	gotWasm, err := maybeRunWasmOpt(origBytes, "auto", &warn)
	if err != nil || !bytes.Equal(gotWasm, origBytes) || !strings.Contains(warn.String(), "wasm-opt not found") {
		t.Fatalf("maybeRunWasmOpt(auto missing) = (len=%d, %v, warn=%q)", len(gotWasm), err, warn.String())
	}
	warn.Reset()
	f := AssembleBundleWithMode("Auto", ModeProd, []byte("// exec"), origBytes)
	if err := compressBundle(&f, "auto", "auto", &warn); err != nil {
		t.Fatalf("compressBundle(auto missing brotli) failed: %v", err)
	}
	if len(f.Gzip["app.wasm"]) == 0 || len(f.Brotli) != 0 || !strings.Contains(warn.String(), "brotli not found") {
		t.Fatalf("expected gzip-only fallback with warning, gz=%d br=%d warn=%q", len(f.Gzip["app.wasm"]), len(f.Brotli), warn.String())
	}
	t.Setenv("PATH", origPath)

	// 3. Explicit missing tool paths fail fast.
	if _, err := maybeRunWasmOpt(origBytes, filepath.Join(tmp, "no-such-wasm-opt"), &warn); err == nil {
		t.Fatal("expected explicit missing wasm-opt to fail")
	}
	if err := compressBundle(&f, "auto", filepath.Join(tmp, "no-such-brotli"), &warn); err == nil {
		t.Fatal("expected explicit missing brotli to fail")
	}

	// 4. Mock wasm-opt success + failure + mock brotli success.
	binDir := filepath.Join(tmp, "bin")
	if err := os.MkdirAll(binDir, 0o755); err != nil {
		t.Fatal(err)
	}
	optMarker := []byte{0x00, 0x61, 0x73, 0x6d, 0x99}
	optScript := writeMockTool(t, binDir, "wasm-opt", `out=""; prev=""; for a in "$@"; do if [ "$prev" = "-o" ]; then out="$a"; fi; prev="$a"; done; printf '\x00asm\x99' > "$out"`)
	badOptScript := writeMockTool(t, binDir, "wasm-opt-fail", `echo boom >&2; exit 3`)
	brScript := writeMockTool(t, binDir, "brotli", `printf 'BR:'; cat`)

	t.Setenv("PATH", binDir+":"+origPath)
	gotOpt, err := maybeRunWasmOpt(origBytes, "auto", &warn)
	if err != nil || !bytes.Equal(gotOpt, optMarker) {
		t.Fatalf("maybeRunWasmOpt(mock) = (%x, %v), want %x", gotOpt, err, optMarker)
	}
	if _, err := maybeRunWasmOpt(origBytes, badOptScript, &warn); err == nil || !strings.Contains(err.Error(), "boom") {
		t.Fatalf("expected failing mock wasm-opt error, got %v", err)
	}

	// 5. Full CLI lifecycle: prod(mock wasm-opt + mock brotli) -> prod(-brotli=off) -> dev.
	outDir := filepath.Join(tmp, "dist-prod")
	var stdout, stderr bytes.Buffer
	if code := runCLI([]string{"build", "-mode=prod", "-wasm-opt=" + optScript, "-brotli=" + brScript, "-wasm", fakeWasm, "-out", outDir}, &stdout, &stderr); code != 0 {
		t.Fatalf("prod build failed (code=%d): %s", code, stderr.String())
	}
	manifestBytes, err := os.ReadFile(filepath.Join(outDir, manifestFilename))
	if err != nil {
		t.Fatalf("missing manifest: %v", err)
	}
	var manifest bundleManifest
	if err := json.Unmarshal(manifestBytes, &manifest); err != nil {
		t.Fatalf("invalid manifest JSON: %v", err)
	}
	if manifest.Mode != ModeProd || len(manifest.Assets) != 8 {
		t.Fatalf("unexpected manifest: %+v", manifest)
	}
	if got, _ := os.ReadFile(filepath.Join(outDir, "app.wasm")); !bytes.Equal(got, optMarker) {
		t.Fatalf("app.wasm = %x, want mock opt output %x", got, optMarker)
	}
	if got, _ := os.ReadFile(filepath.Join(outDir, "app.wasm.br")); !bytes.HasPrefix(got, []byte("BR:")) {
		t.Fatalf("app.wasm.br = %q, want BR: prefix", got)
	}

	// prod(-debug) skips wasm-opt implicitly and keeps original bytes.
	dbgDir := filepath.Join(tmp, "dist-debug")
	stdout.Reset()
	stderr.Reset()
	if code := runCLI([]string{"build", "-mode=prod", "-debug", "-brotli=" + brScript, "-wasm", fakeWasm, "-out", dbgDir}, &stdout, &stderr); code != 0 {
		t.Fatalf("prod -debug build failed (code=%d): %s", code, stderr.String())
	}
	if got, _ := os.ReadFile(filepath.Join(dbgDir, "app.wasm")); !bytes.Equal(got, origBytes) {
		t.Fatalf("prod -debug should skip wasm-opt, got %x want %x", got, origBytes)
	}

	// Rebuild prod with -brotli=off -> stale .br removed.
	stdout.Reset()
	stderr.Reset()
	if code := runCLI([]string{"build", "-mode=prod", "-wasm-opt=off", "-brotli=off", "-wasm", fakeWasm, "-out", outDir}, &stdout, &stderr); code != 0 {
		t.Fatalf("prod(-brotli=off) build failed (code=%d): %s", code, stderr.String())
	}
	if _, err := os.Stat(filepath.Join(outDir, "app.wasm.br")); !os.IsNotExist(err) {
		t.Fatalf("expected stale app.wasm.br removed, err=%v", err)
	}

	// Rebuild dev -> all .gz/.br/manifest removed.
	stdout.Reset()
	stderr.Reset()
	if code := runCLI([]string{"build", "-mode=dev", "-wasm", fakeWasm, "-out", outDir}, &stdout, &stderr); code != 0 {
		t.Fatalf("dev rebuild failed (code=%d): %s", code, stderr.String())
	}
	for _, absent := range []string{"app.wasm.gz", "app.wasm.br", manifestFilename} {
		if _, err := os.Stat(filepath.Join(outDir, absent)); !os.IsNotExist(err) {
			t.Fatalf("expected stale %s removed after dev rebuild, err=%v", absent, err)
		}
	}
}

func TestCLIServePkgProdMode(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping real js/wasm compile in short mode")
	}
	binDir := t.TempDir()
	brScript := writeMockTool(t, binDir, "brotli", `printf 'BR:'; cat`)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	// Build a minimal command bundle directly via prepareBundleWithOptions to verify
	// all serve -pkg flags (mode, tags, debug, wasm-opt, compress, brotli) propagate.
	opts := BuildOptions{
		Pkg:      "github.com/linuxsong/ambi/internal/cmd/web-platform-smoke",
		Title:    "ServePkgProd",
		Mode:     ModeProd,
		WasmOpt:  "off",
		Compress: "auto",
		Brotli:   brScript,
	}
	var stderr bytes.Buffer
	files, err := prepareBundleWithOptions(opts, &stderr)
	if err != nil {
		t.Fatalf("prepareBundleWithOptions failed: %v", err)
	}
	pr, pw := io.Pipe()
	errCh := make(chan error, 1)
	go func() {
		errCh <- serveBundleWithMode(ctx, "127.0.0.1:0", files, opts.Mode, pw)
		_ = pw.Close()
	}()
	line, err := bufio.NewReader(pr).ReadString('\n')
	if err != nil {
		t.Fatalf("read AMBI_WEB_URL failed: %v", err)
	}
	urlStr := strings.TrimPrefix(strings.TrimSpace(line), "AMBI_WEB_URL=")
	req, err := http.NewRequest(http.MethodGet, urlStr+"app.wasm", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Accept-Encoding", "br")
	resp, err := (&http.Client{Timeout: 5 * time.Second}).Do(req)
	if err != nil {
		t.Fatalf("GET app.wasm failed: %v", err)
	}
	body, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK || resp.Header.Get("Content-Encoding") != "br" || !bytes.HasPrefix(body, []byte("BR:")) {
		t.Fatalf("serve -pkg prod mismatch: code=%d hdr=%v bodyPrefix=%q", resp.StatusCode, resp.Header, body[:min(8, len(body))])
	}
	cancel()
	if err := <-errCh; err != nil {
		t.Fatalf("serveBundleWithMode returned error: %v", err)
	}

	// Verify runServe rejects conflicting -debug + explicit -wasm-opt when -pkg is passed.
	var stdout bytes.Buffer
	stderr.Reset()
	if code := runCLI([]string{"serve", "-pkg", "github.com/linuxsong/ambi/internal/cmd/web-platform-smoke", "-mode=prod", "-debug", "-wasm-opt=auto"}, &stdout, &stderr); code != 2 || !strings.Contains(stderr.String(), "-debug cannot be combined") {
		t.Fatalf("serve -pkg flag propagation failed: code=%d stderr=%q", code, stderr.String())
	}
}
