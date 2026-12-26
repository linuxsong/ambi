//go:build !js

package main

import (
	"bufio"
	"bytes"
	"context"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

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
