//go:build !js

package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"flag"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"slices"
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

	// Verify prepareBundle thin wrapper works for dev defaults.
	if wrapped, err := prepareBundle("", "Wrap", fakeWasm); err != nil || len(wrapped.AppWasm) != 8 {
		t.Fatalf("prepareBundle failed: err=%v len=%d", err, len(wrapped.AppWasm))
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

	// 4. Mock wasm-opt success + failure + empty output + mock brotli success/failure/empty.
	binDir := filepath.Join(tmp, "bin")
	if err := os.MkdirAll(binDir, 0o755); err != nil {
		t.Fatal(err)
	}
	optMarker := []byte{0x00, 0x61, 0x73, 0x6d, 0x99}
	optScript := writeMockTool(t, binDir, "wasm-opt", `out=""; prev=""; for a in "$@"; do if [ "$prev" = "-o" ]; then out="$a"; fi; prev="$a"; done; printf '\x00asm\x99' > "$out"`)
	badOptScript := writeMockTool(t, binDir, "wasm-opt-fail", `echo boom >&2; exit 3`)
	emptyOptScript := writeMockTool(t, binDir, "wasm-opt-empty", `out=""; prev=""; for a in "$@"; do if [ "$prev" = "-o" ]; then out="$a"; fi; prev="$a"; done; : > "$out"`)
	brScript := writeMockTool(t, binDir, "brotli", `printf 'BR:'; cat`)
	badBrScript := writeMockTool(t, binDir, "brotli-fail", `echo br-boom >&2; exit 4`)
	emptyBrScript := writeMockTool(t, binDir, "brotli-empty", `cat >/dev/null`)

	t.Setenv("PATH", binDir+":"+origPath)
	gotOpt, err := maybeRunWasmOpt(origBytes, "auto", &warn)
	if err != nil || !bytes.Equal(gotOpt, optMarker) {
		t.Fatalf("maybeRunWasmOpt(mock) = (%x, %v), want %x", gotOpt, err, optMarker)
	}
	if _, err := maybeRunWasmOpt(origBytes, badOptScript, &warn); err == nil || !strings.Contains(err.Error(), "boom") {
		t.Fatalf("expected failing mock wasm-opt error, got %v", err)
	}
	if _, err := maybeRunWasmOpt(origBytes, emptyOptScript, &warn); err == nil || !strings.Contains(err.Error(), "empty output") {
		t.Fatalf("expected empty mock wasm-opt error, got %v", err)
	}
	if _, err := runBrotli(badBrScript, origBytes); err == nil || !strings.Contains(err.Error(), "br-boom") {
		t.Fatalf("expected failing mock brotli error, got %v", err)
	}
	if _, err := runBrotli(emptyBrScript, origBytes); err == nil || !strings.Contains(err.Error(), "empty output") {
		t.Fatalf("expected empty mock brotli error, got %v", err)
	}

	// -compress=gzip generates .gz only and must never probe or invoke brotli.
	gzOnly := AssembleBundleWithMode("GzOnly", ModeProd, []byte("// exec"), origBytes)
	if err := compressBundle(&gzOnly, "gzip", badBrScript, &warn); err != nil {
		t.Fatalf("compressBundle(gzip) must not invoke brotli: %v", err)
	}
	if len(gzOnly.Gzip["app.wasm"]) == 0 || len(gzOnly.Brotli) != 0 {
		t.Fatalf("compressBundle(gzip) expected gzip-only sidecars, gz=%d br=%d", len(gzOnly.Gzip["app.wasm"]), len(gzOnly.Brotli))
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
	var appEntry manifestAsset
	for _, entry := range manifest.Assets {
		if entry.Name == "app.wasm" {
			appEntry = entry
		}
	}
	if !appEntry.Hashed || !isHashedAssetFilename("app.wasm", appEntry.File) {
		t.Fatalf("expected hashed app.wasm entry in manifest, got %+v", appEntry)
	}
	if got, _ := os.ReadFile(filepath.Join(outDir, appEntry.File)); !bytes.Equal(got, optMarker) {
		t.Fatalf("%s = %x, want mock opt output %x", appEntry.File, got, optMarker)
	}
	if got, _ := os.ReadFile(filepath.Join(outDir, appEntry.File+".br")); !bytes.HasPrefix(got, []byte("BR:")) {
		t.Fatalf("%s.br = %q, want BR: prefix", appEntry.File, got)
	}

	// prod(-debug) skips wasm-opt implicitly and keeps original bytes.
	dbgDir := filepath.Join(tmp, "dist-debug")
	stdout.Reset()
	stderr.Reset()
	if code := runCLI([]string{"build", "-mode=prod", "-debug", "-brotli=" + brScript, "-wasm", fakeWasm, "-out", dbgDir}, &stdout, &stderr); code != 0 {
		t.Fatalf("prod -debug build failed (code=%d): %s", code, stderr.String())
	}
	dbgLoaded, err := LoadBundle(dbgDir)
	if err != nil {
		t.Fatalf("LoadBundle(dbgDir) failed: %v", err)
	}
	if !bytes.Equal(dbgLoaded.AppWasm, origBytes) {
		t.Fatalf("prod -debug should skip wasm-opt, got %x want %x", dbgLoaded.AppWasm, origBytes)
	}

	// Rebuild prod with -brotli=off -> stale hashed .br removed.
	stdout.Reset()
	stderr.Reset()
	if code := runCLI([]string{"build", "-mode=prod", "-wasm-opt=off", "-brotli=off", "-wasm", fakeWasm, "-out", outDir}, &stdout, &stderr); code != 0 {
		t.Fatalf("prod(-brotli=off) build failed (code=%d): %s", code, stderr.String())
	}
	if _, err := os.Stat(filepath.Join(outDir, appEntry.File+".br")); !os.IsNotExist(err) {
		t.Fatalf("expected stale %s.br removed, err=%v", appEntry.File, err)
	}
	if _, err := os.Stat(filepath.Join(outDir, appEntry.File)); !os.IsNotExist(err) {
		t.Fatalf("expected stale %s removed after wasm-opt=off rebuild, err=%v", appEntry.File, err)
	}

	// Rebuild dev -> all hashed files, .gz/.br, and manifest removed.
	stdout.Reset()
	stderr.Reset()
	if code := runCLI([]string{"build", "-mode=dev", "-wasm", fakeWasm, "-out", outDir}, &stdout, &stderr); code != 0 {
		t.Fatalf("dev rebuild failed (code=%d): %s", code, stderr.String())
	}
	for _, absent := range []string{appEntry.File, appEntry.File + ".gz", appEntry.File + ".br", "app.wasm.gz", "app.wasm.br", manifestFilename} {
		if _, err := os.Stat(filepath.Join(outDir, absent)); !os.IsNotExist(err) {
			t.Fatalf("expected stale %s removed after dev rebuild, err=%v", absent, err)
		}
	}
	if _, err := os.Stat(filepath.Join(outDir, "app.wasm")); err != nil {
		t.Fatalf("expected unhashed app.wasm after dev rebuild: %v", err)
	}
}

func TestResolveBuildOptionsAndWasmBuildArgs(t *testing.T) {
	cases := []struct {
		name         string
		args         []string
		wantErr      string
		wantMode     BundleMode
		wantOpt      string
		wantCompress string
		wantBrotli   string
	}{
		{name: "dev_defaults", wantMode: ModeDev, wantOpt: "off", wantCompress: "off", wantBrotli: "off"},
		{name: "prod_defaults", args: []string{"-mode=prod"}, wantMode: ModeProd, wantOpt: "auto", wantCompress: "auto", wantBrotli: "auto"},
		{name: "prod_compress_gzip", args: []string{"-mode=prod", "-compress=gzip"}, wantMode: ModeProd, wantOpt: "auto", wantCompress: "gzip", wantBrotli: "off"},
		{name: "invalid_mode", args: []string{"-mode=staging"}, wantErr: "invalid mode"},
		{name: "empty_wasm_opt", args: []string{"-wasm-opt="}, wantErr: "empty -wasm-opt"},
		{name: "debug_conflicts_wasm_opt", args: []string{"-debug", "-wasm-opt=auto"}, wantErr: "-debug cannot be combined"},
		{name: "invalid_compress", args: []string{"-compress=lz4"}, wantErr: "invalid -compress"},
		{name: "empty_brotli", args: []string{"-compress=auto", "-brotli="}, wantErr: "empty -brotli"},
		{name: "brotli_with_compress_off", args: []string{"-compress=off", "-brotli=auto"}, wantErr: "requires -compress=auto"},
		{name: "brotli_with_compress_gzip", args: []string{"-compress=gzip", "-brotli=auto"}, wantErr: "requires -compress=auto"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			fs := flag.NewFlagSet(tc.name, flag.ContinueOnError)
			fs.SetOutput(io.Discard)
			bf := registerBuildFlags(fs)
			if err := fs.Parse(tc.args); err != nil {
				t.Fatalf("parse failed: %v", err)
			}
			opts, err := resolveBuildOptions(fs, bf, "pkg", "title", "")
			if tc.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("err = %v, want substring %q", err, tc.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected err: %v", err)
			}
			if opts.Mode != tc.wantMode || opts.WasmOpt != tc.wantOpt || opts.Compress != tc.wantCompress || opts.Brotli != tc.wantBrotli {
				t.Fatalf("got opts=%+v, want mode=%s opt=%s compress=%s brotli=%s",
					opts, tc.wantMode, tc.wantOpt, tc.wantCompress, tc.wantBrotli)
			}
		})
	}

	gotRelease := wasmBuildArgs(BuildOptions{Pkg: "./app", Tags: "ambi_web_no_gofont"}, "/tmp/out.wasm")
	wantRelease := []string{"build", "-trimpath", "-ldflags=-s -w", "-tags", "ambi_web_no_gofont", "-o", "/tmp/out.wasm", "./app"}
	if !slices.Equal(gotRelease, wantRelease) {
		t.Fatalf("wasmBuildArgs(release) = %v, want %v", gotRelease, wantRelease)
	}
	gotDebug := wasmBuildArgs(BuildOptions{Pkg: "./app", Debug: true}, "/tmp/out.wasm")
	wantDebug := []string{"build", "-o", "/tmp/out.wasm", "./app"}
	if !slices.Equal(gotDebug, wantDebug) {
		t.Fatalf("wasmBuildArgs(debug) = %v, want %v", gotDebug, wantDebug)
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

	// Flow directly through runServeContext so serve -pkg flag wiring and prod HTTP semantics are exercised end to end.
	var stderr bytes.Buffer
	pr, pw := io.Pipe()
	exitCh := make(chan int, 1)
	go func() {
		exitCh <- runServeContext(ctx, []string{
			"-pkg", "github.com/linuxsong/ambi/internal/cmd/web-platform-smoke",
			"-mode=prod",
			"-wasm-opt=off",
			"-brotli=" + brScript,
			"-title", "ServePkgProd",
		}, pw, &stderr)
		_ = pw.Close()
	}()
	line, err := bufio.NewReader(pr).ReadString('\n')
	if err != nil {
		t.Fatalf("read AMBI_WEB_URL failed: %v (stderr=%s)", err, stderr.String())
	}
	urlStr := strings.TrimPrefix(strings.TrimSpace(line), "AMBI_WEB_URL=")
	client := &http.Client{Timeout: 5 * time.Second}
	indexResp, err := client.Get(urlStr)
	if err != nil {
		t.Fatalf("GET / failed: %v", err)
	}
	indexBody, _ := io.ReadAll(indexResp.Body)
	_ = indexResp.Body.Close()
	if indexResp.StatusCode != http.StatusOK || indexResp.Header.Get("Cache-Control") != "public, no-cache" {
		t.Fatalf("serve -pkg prod index mismatch: code=%d hdr=%v", indexResp.StatusCode, indexResp.Header)
	}
	indexStr := string(indexBody)
	_, rest, ok := strings.Cut(indexStr, `<script type="application/json" id="ambi-bundle-assets">`)
	if !ok {
		t.Fatalf("prod index missing #ambi-bundle-assets: %s", indexStr)
	}
	rawJSON, _, ok := strings.Cut(rest, `</script>`)
	if !ok {
		t.Fatalf("prod index malformed #ambi-bundle-assets: %s", indexStr)
	}
	var payload bundleAssetsPayload
	if err := json.Unmarshal([]byte(rawJSON), &payload); err != nil {
		t.Fatalf("invalid #ambi-bundle-assets JSON: %v", err)
	}
	appRel := strings.TrimPrefix(payload.AppWasm, "./")
	if !isHashedAssetFilename("app.wasm", appRel) {
		t.Fatalf("expected hashed appWasm in index JSON, got %q", payload.AppWasm)
	}
	if !strings.Contains(indexStr, `<link rel="preload" href="./`+appRel+`" as="fetch">`) {
		t.Fatalf("prod index missing app.wasm fetch preload: %s", indexStr)
	}

	req, err := http.NewRequest(http.MethodGet, urlStr+appRel, nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Accept-Encoding", "br")
	resp, err := client.Do(req)
	if err != nil {
		t.Fatalf("GET %s failed: %v", appRel, err)
	}
	body, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK || resp.Header.Get("Content-Encoding") != "br" || resp.Header.Get("Cache-Control") != "public, max-age=31536000, immutable" || !bytes.HasPrefix(body, []byte("BR:")) {
		t.Fatalf("serve -pkg prod mismatch: code=%d hdr=%v bodyPrefix=%q", resp.StatusCode, resp.Header, body[:min(8, len(body))])
	}
	oldResp, err := client.Get(urlStr + "app.wasm")
	if err != nil {
		t.Fatalf("GET unhashed app.wasm failed: %v", err)
	}
	_ = oldResp.Body.Close()
	if oldResp.StatusCode != http.StatusNotFound {
		t.Fatalf("serve -pkg prod unhashed /app.wasm = %d, want 404", oldResp.StatusCode)
	}
	cancel()
	if code := <-exitCh; code != 0 {
		t.Fatalf("runServeContext exited with %d: %s", code, stderr.String())
	}

	// Verify runServeContext rejects conflicting -debug + explicit -wasm-opt when -pkg is passed.
	var stdout bytes.Buffer
	stderr.Reset()
	if code := runServeContext(context.Background(), []string{"-pkg", "github.com/linuxsong/ambi/internal/cmd/web-platform-smoke", "-mode=prod", "-debug", "-wasm-opt=auto"}, &stdout, &stderr); code != 2 || !strings.Contains(stderr.String(), "-debug cannot be combined") {
		t.Fatalf("serve -pkg flag propagation failed: code=%d stderr=%q", code, stderr.String())
	}

	// Verify serve -dir defaults to dev mode and never auto-upgrades even when sidecars exist.
	dir := t.TempDir()
	prodFiles := AssembleBundleWithMode("DevDir", ModeProd, []byte("// exec"), []byte{0x00, 0x61, 0x73, 0x6d})
	prodFiles.Gzip = map[string][]byte{"app.wasm": []byte("gz")}
	prodFiles.Brotli = map[string][]byte{"app.wasm": []byte("br")}
	prodManifest, err := buildManifest(prodFiles, ModeProd)
	if err != nil {
		t.Fatal(err)
	}
	prodFiles.Manifest = prodManifest
	if err := WriteBundle(dir, prodFiles); err != nil {
		t.Fatal(err)
	}
	ctx2, cancel2 := context.WithCancel(context.Background())
	defer cancel2()
	pr2, pw2 := io.Pipe()
	exitCh2 := make(chan int, 1)
	stderr.Reset()
	go func() {
		exitCh2 <- runServeContext(ctx2, []string{"-dir", dir}, pw2, &stderr)
		_ = pw2.Close()
	}()
	line2, err := bufio.NewReader(pr2).ReadString('\n')
	if err != nil {
		t.Fatalf("read dev AMBI_WEB_URL failed: %v (stderr=%s)", err, stderr.String())
	}
	url2 := strings.TrimPrefix(strings.TrimSpace(line2), "AMBI_WEB_URL=")
	req2, err := http.NewRequest(http.MethodGet, url2+prodFiles.AssetNames["app.wasm"], nil)
	if err != nil {
		t.Fatal(err)
	}
	req2.Header.Set("Accept-Encoding", "br, gzip")
	resp2, err := client.Do(req2)
	if err != nil {
		t.Fatalf("GET dev app.wasm failed: %v", err)
	}
	_ = resp2.Body.Close()
	if resp2.StatusCode != http.StatusOK || resp2.Header.Get("Content-Encoding") != "" || resp2.Header.Get("Cache-Control") != "no-store" {
		t.Fatalf("serve -dir default must stay dev: code=%d hdr=%v", resp2.StatusCode, resp2.Header)
	}
	cancel2()
	if code := <-exitCh2; code != 0 {
		t.Fatalf("runServeContext(-dir) exited with %d: %s", code, stderr.String())
	}
}
