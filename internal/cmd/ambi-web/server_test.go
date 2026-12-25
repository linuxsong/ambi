package main

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLocateWasmExec(t *testing.T) {
	if _, err := LocateWasmExec(""); err == nil {
		t.Fatal("expected error for empty GOROOT")
	}
	if _, err := LocateWasmExec(t.TempDir()); err == nil {
		t.Fatal("expected error when wasm_exec.js is missing")
	}

	// Legacy misc/wasm layout.
	legacyRoot := t.TempDir()
	legacyPath := filepath.Join(legacyRoot, "misc", "wasm", "wasm_exec.js")
	if err := os.MkdirAll(filepath.Dir(legacyPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(legacyPath, []byte("// legacy"), 0o644); err != nil {
		t.Fatal(err)
	}
	got, err := LocateWasmExec(legacyRoot)
	if err != nil || got != legacyPath {
		t.Fatalf("LocateWasmExec(legacy) = (%q, %v), want %q", got, err, legacyPath)
	}

	// Modern lib/wasm layout takes precedence.
	modernPath := filepath.Join(legacyRoot, "lib", "wasm", "wasm_exec.js")
	if err := os.MkdirAll(filepath.Dir(modernPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(modernPath, []byte("// modern"), 0o644); err != nil {
		t.Fatal(err)
	}
	got, err = LocateWasmExec(legacyRoot)
	if err != nil || got != modernPath {
		t.Fatalf("LocateWasmExec(modern) = (%q, %v), want %q", got, err, modernPath)
	}
}

func TestRenderIndexHTMLEscapesTitle(t *testing.T) {
	htmlBytes := RenderIndexHTML(`<script>alert("x")</script>`)
	htmlStr := string(htmlBytes)
	if strings.Contains(htmlStr, "<script>alert") {
		t.Fatalf("title was not escaped: %s", htmlStr)
	}
	if !strings.Contains(htmlStr, `&lt;script&gt;alert(&#34;x&#34;)&lt;/script&gt;`) {
		t.Fatalf("missing escaped title in HTML: %s", htmlStr)
	}
	if !strings.Contains(htmlStr, `src="./host.mjs"`) {
		t.Fatalf("missing host.mjs module script: %s", htmlStr)
	}
}

func TestWriteLoadBundleAndHandler(t *testing.T) {
	files := AssembleBundle("Ambi Test", []byte("// wasm_exec"), []byte{0x00, 0x61, 0x73, 0x6d})
	dir := filepath.Join(t.TempDir(), "bundle")
	if err := WriteBundle(dir, files); err != nil {
		t.Fatalf("WriteBundle failed: %v", err)
	}
	loaded, err := LoadBundle(dir)
	if err != nil {
		t.Fatalf("LoadBundle failed: %v", err)
	}

	handler := NewHandler(loaded)
	cases := []struct {
		path   string
		status int
		ctype  string
		want   []byte
	}{
		{"/", http.StatusOK, "text/html; charset=utf-8", files.IndexHTML},
		{"/index.html", http.StatusOK, "text/html; charset=utf-8", files.IndexHTML},
		{"/host.mjs", http.StatusOK, "text/javascript; charset=utf-8", files.HostJS},
		{"/worker.mjs", http.StatusOK, "text/javascript; charset=utf-8", files.WorkerJS},
		{"/gpu_executor.mjs", http.StatusOK, "text/javascript; charset=utf-8", files.GPUExecutorJS},
		{"/webgl2_executor.mjs", http.StatusOK, "text/javascript; charset=utf-8", files.WebGL2ExecutorJS},
		{"/webgl2_shaders_gen.mjs", http.StatusOK, "text/javascript; charset=utf-8", files.WebGL2ShadersJS},
		{"/wasm_exec.js", http.StatusOK, "text/javascript; charset=utf-8", files.WasmExecJS},
		{"/app.wasm", http.StatusOK, "application/wasm", files.AppWasm},
		{"/missing.js", http.StatusNotFound, "", nil},
	}
	for _, tc := range cases {
		req := httptest.NewRequest(http.MethodGet, tc.path, nil)
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if rec.Code != tc.status {
			t.Fatalf("GET %s status = %d, want %d", tc.path, rec.Code, tc.status)
		}
		if tc.status == http.StatusOK {
			if got := rec.Header().Get("Content-Type"); got != tc.ctype {
				t.Fatalf("GET %s Content-Type = %q, want %q", tc.path, got, tc.ctype)
			}
			if got := rec.Header().Get("Cache-Control"); got != "no-store" {
				t.Fatalf("GET %s Cache-Control = %q, want no-store", tc.path, got)
			}
			if !bytes.Equal(rec.Body.Bytes(), tc.want) {
				t.Fatalf("GET %s body len=%d mismatch expected asset len=%d", tc.path, rec.Body.Len(), len(tc.want))
			}
		}
	}

	postReq := httptest.NewRequest(http.MethodPost, "/", nil)
	postRec := httptest.NewRecorder()
	handler.ServeHTTP(postRec, postReq)
	if postRec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("POST / status = %d, want 405", postRec.Code)
	}

	// LoadBundle rejects truncated empty bundle assets symmetrically with WriteBundle.
	if err := os.WriteFile(filepath.Join(dir, "app.wasm"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadBundle(dir); err == nil || !strings.Contains(err.Error(), "empty bundle asset") {
		t.Fatalf("LoadBundle(empty app.wasm) = %v, want empty bundle asset error", err)
	}
}
