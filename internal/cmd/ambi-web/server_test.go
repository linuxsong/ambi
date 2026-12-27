//go:build !js

package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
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

func TestRenderIndexHTMLEscapesTitleAndPreloadsHostOnly(t *testing.T) {
	for _, mode := range []BundleMode{ModeDev, ModeProd} {
		htmlBytes := RenderIndexHTMLWithMode(`<script>alert("x")</script>`, mode)
		htmlStr := string(htmlBytes)
		if strings.Contains(htmlStr, "<script>alert") {
			t.Fatalf("mode=%s title was not escaped: %s", mode, htmlStr)
		}
		if !strings.Contains(htmlStr, `&lt;script&gt;alert(&#34;x&#34;)&lt;/script&gt;`) {
			t.Fatalf("mode=%s missing escaped title in HTML: %s", mode, htmlStr)
		}
		if !strings.Contains(htmlStr, `<link rel="modulepreload" href="./host.mjs">`) {
			t.Fatalf("mode=%s missing host.mjs modulepreload: %s", mode, htmlStr)
		}
		if strings.Contains(htmlStr, `href="./app.wasm"`) {
			t.Fatalf("mode=%s must not preload app.wasm in stage 7A: %s", mode, htmlStr)
		}
		if !strings.Contains(htmlStr, `src="./host.mjs"`) {
			t.Fatalf("mode=%s missing host.mjs module script: %s", mode, htmlStr)
		}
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
		{"/bundle-manifest.json", http.StatusNotFound, "", nil},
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
			if got := rec.Header().Get("Content-Length"); got != strconv.Itoa(len(tc.want)) {
				t.Fatalf("GET %s Content-Length = %q, want %d", tc.path, got, len(tc.want))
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

func TestWriteBundleCleansStaleSidecarsAndManifest(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "bundle")
	files := AssembleBundleWithMode("Cleanup", ModeProd, []byte("// wasm_exec"), []byte{0x00, 0x61, 0x73, 0x6d})
	files.Gzip = map[string][]byte{"app.wasm": []byte("gz-wasm")}
	files.Brotli = map[string][]byte{"app.wasm": []byte("br-wasm")}
	files.Manifest = []byte(`{"mode":"prod"}`)

	if err := WriteBundle(dir, files); err != nil {
		t.Fatalf("WriteBundle prod(gz+br) failed: %v", err)
	}
	for _, name := range []string{"app.wasm.gz", "app.wasm.br", manifestFilename} {
		if _, err := os.Stat(filepath.Join(dir, name)); err != nil {
			t.Fatalf("expected %s to exist: %v", name, err)
		}
	}

	// prod(gz+br) -> prod(-brotli=off): .br must be removed while .gz and manifest stay.
	files.Brotli = nil
	if err := WriteBundle(dir, files); err != nil {
		t.Fatalf("WriteBundle prod(gz-only) failed: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "app.wasm.br")); !os.IsNotExist(err) {
		t.Fatalf("expected stale app.wasm.br to be removed, err=%v", err)
	}
	for _, name := range []string{"app.wasm.gz", manifestFilename} {
		if _, err := os.Stat(filepath.Join(dir, name)); err != nil {
			t.Fatalf("expected %s to remain: %v", name, err)
		}
	}

	// prod -> dev: all sidecars and manifest must be removed.
	devFiles := AssembleBundleWithMode("Cleanup", ModeDev, []byte("// wasm_exec"), []byte{0x00, 0x61, 0x73, 0x6d})
	if err := WriteBundle(dir, devFiles); err != nil {
		t.Fatalf("WriteBundle dev failed: %v", err)
	}
	for _, name := range []string{"app.wasm.gz", "app.wasm.br", manifestFilename} {
		if _, err := os.Stat(filepath.Join(dir, name)); !os.IsNotExist(err) {
			t.Fatalf("expected stale %s to be removed in dev mode, err=%v", name, err)
		}
	}
}

func TestLoadBundleRejectsEmptySidecars(t *testing.T) {
	for _, ext := range []string{".gz", ".br"} {
		t.Run(ext, func(t *testing.T) {
			dir := filepath.Join(t.TempDir(), "bundle")
			files := AssembleBundle("Sidecar", []byte("// wasm_exec"), []byte{0x00, 0x61, 0x73, 0x6d})
			if err := WriteBundle(dir, files); err != nil {
				t.Fatal(err)
			}
			target := "app.wasm" + ext
			if err := os.WriteFile(filepath.Join(dir, target), nil, 0o644); err != nil {
				t.Fatal(err)
			}
			if _, err := LoadBundle(dir); err == nil || !strings.Contains(err.Error(), "empty bundle asset "+target) {
				t.Fatalf("LoadBundle(empty %s) = %v, want empty bundle asset error", target, err)
			}
		})
	}
}

func TestHandlerDevAndProdRFC9110(t *testing.T) {
	rawWasm := []byte{0x00, 0x61, 0x73, 0x6d, 0x01, 0x00, 0x00, 0x00}
	gzWasm := []byte("fake-gzip-bytes")
	brWasm := []byte("fake-brotli")
	sum := sha256.Sum256(rawWasm)
	sha16 := hex.EncodeToString(sum[:8])
	etagID := `"` + sha16 + `"`
	etagGZ := `"` + sha16 + `-gzip"`
	etagBR := `"` + sha16 + `-br"`

	files := AssembleBundleWithMode("RFC", ModeProd, []byte("// wasm_exec"), rawWasm)
	files.Gzip = map[string][]byte{"app.wasm": gzWasm}
	files.Brotli = map[string][]byte{"app.wasm": brWasm}
	files.Manifest = []byte(`{"mode":"prod"}`)

	// Dev mode never upgrades to prod even when sidecars are populated.
	devHandler := NewHandlerWithMode(files, ModeDev)
	devReq := httptest.NewRequest(http.MethodGet, "/app.wasm", nil)
	devReq.Header.Add("Accept-Encoding", "br, gzip")
	devRec := httptest.NewRecorder()
	devHandler.ServeHTTP(devRec, devReq)
	if devRec.Code != http.StatusOK ||
		devRec.Header().Get("Content-Encoding") != "" ||
		devRec.Header().Get("Vary") != "" ||
		devRec.Header().Get("Cache-Control") != "no-store" ||
		devRec.Header().Get("ETag") != etagID ||
		!bytes.Equal(devRec.Body.Bytes(), rawWasm) {
		t.Fatalf("dev handler unexpectedly negotiated: code=%d hdr=%v body=%q", devRec.Code, devRec.Header(), devRec.Body.Bytes())
	}

	// Dev HEAD carries Content-Length and If-None-Match yields 304 with empty body.
	devHead := httptest.NewRequest(http.MethodHead, "/app.wasm", nil)
	devHeadRec := httptest.NewRecorder()
	devHandler.ServeHTTP(devHeadRec, devHead)
	if devHeadRec.Code != http.StatusOK || devHeadRec.Header().Get("Content-Length") != strconv.Itoa(len(rawWasm)) || devHeadRec.Body.Len() != 0 {
		t.Fatalf("dev HEAD mismatch: code=%d cl=%q len=%d", devHeadRec.Code, devHeadRec.Header().Get("Content-Length"), devHeadRec.Body.Len())
	}
	dev304 := httptest.NewRequest(http.MethodGet, "/app.wasm", nil)
	dev304.Header.Set("If-None-Match", "W/"+etagID)
	dev304Rec := httptest.NewRecorder()
	devHandler.ServeHTTP(dev304Rec, dev304)
	if dev304Rec.Code != http.StatusNotModified || dev304Rec.Body.Len() != 0 || dev304Rec.Header().Get("ETag") != etagID {
		t.Fatalf("dev 304 mismatch: code=%d hdr=%v len=%d", dev304Rec.Code, dev304Rec.Header(), dev304Rec.Body.Len())
	}

	// Prod mode negotiation, caching headers, manifest 404, ETag, and 304.
	prodHandler := NewHandlerWithMode(files, ModeProd)

	for _, tc := range []struct {
		path   string
		wantCC string
		status int
	}{
		{"/", "no-cache", http.StatusOK},
		{"/index.html", "no-cache", http.StatusOK},
		{"/app.wasm", "public, max-age=31536000, immutable", http.StatusOK},
		{"/bundle-manifest.json", "", http.StatusNotFound},
	} {
		req := httptest.NewRequest(http.MethodGet, tc.path, nil)
		rec := httptest.NewRecorder()
		prodHandler.ServeHTTP(rec, req)
		if rec.Code != tc.status {
			t.Fatalf("prod GET %s status=%d, want %d", tc.path, rec.Code, tc.status)
		}
		if tc.status == http.StatusOK {
			if rec.Header().Get("Cache-Control") != tc.wantCC || rec.Header().Get("Vary") != "Accept-Encoding" {
				t.Fatalf("prod GET %s hdr=%v, want cc=%q Vary=Accept-Encoding", tc.path, rec.Header(), tc.wantCC)
			}
		}
	}

	negCases := []struct {
		name     string
		headers  []string
		wantEnc  string
		wantETag string
		wantBody []byte
	}{
		{name: "br_wins_tie_case_insensitive", headers: []string{"GZIP, BR"}, wantEnc: "br", wantETag: etagBR, wantBody: brWasm},
		{name: "multi_header_merge_br_q0_picks_gzip", headers: []string{"br;q=0", "gzip"}, wantEnc: "gzip", wantETag: etagGZ, wantBody: gzWasm},
		{name: "weighted_gzip_over_br", headers: []string{"br;q=0.5, gzip;q=0.9"}, wantEnc: "gzip", wantETag: etagGZ, wantBody: gzWasm},
		{name: "explicit_identity_beats_lower_gzip", headers: []string{"identity;q=1.0, gzip;q=0.9"}, wantEnc: "", wantETag: etagID, wantBody: rawWasm},
		{name: "invalid_q_rejected", headers: []string{"br;q=1.5, gzip;q=-0.1, deflate;q=abc"}, wantEnc: "", wantETag: etagID, wantBody: rawWasm},
		{name: "wildcard_allows_br", headers: []string{"*;q=0.8"}, wantEnc: "br", wantETag: etagBR, wantBody: brWasm},
		{name: "wildcard_zero_falls_back_identity", headers: []string{"*;q=0"}, wantEnc: "", wantETag: etagID, wantBody: rawWasm},
		{name: "all_zero_falls_back_identity", headers: []string{"br;q=0, gzip;q=0, identity;q=0"}, wantEnc: "", wantETag: etagID, wantBody: rawWasm},
	}
	for _, tc := range negCases {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, "/app.wasm", nil)
			for _, h := range tc.headers {
				req.Header.Add("Accept-Encoding", h)
			}
			rec := httptest.NewRecorder()
			prodHandler.ServeHTTP(rec, req)
			if rec.Code != http.StatusOK ||
				rec.Header().Get("Content-Encoding") != tc.wantEnc ||
				rec.Header().Get("ETag") != tc.wantETag ||
				rec.Header().Get("Vary") != "Accept-Encoding" ||
				rec.Header().Get("Content-Length") != strconv.Itoa(len(tc.wantBody)) ||
				!bytes.Equal(rec.Body.Bytes(), tc.wantBody) {
				t.Fatalf("prod negotiation %s got code=%d hdr=%v body=%q", tc.name, rec.Code, rec.Header(), rec.Body.Bytes())
			}
		})
	}

	// If-None-Match supports weak tags, quoted commas, multiple headers, and "*".
	for _, tc := range []struct {
		name string
		inm  []string
		ae   string
		want int
		etag string
		enc  string
	}{
		{name: "weak_match_br", inm: []string{`"other,tag"`, `W/` + etagBR}, ae: "br", want: http.StatusNotModified, etag: etagBR, enc: "br"},
		{name: "wildcard_match", inm: []string{"*"}, ae: "gzip", want: http.StatusNotModified, etag: etagGZ, enc: "gzip"},
		{name: "mismatch_returns_200", inm: []string{etagID}, ae: "br", want: http.StatusOK, etag: etagBR, enc: "br"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, "/app.wasm", nil)
			req.Header.Set("Accept-Encoding", tc.ae)
			for _, v := range tc.inm {
				req.Header.Add("If-None-Match", v)
			}
			rec := httptest.NewRecorder()
			prodHandler.ServeHTTP(rec, req)
			if rec.Code != tc.want || rec.Header().Get("ETag") != tc.etag || rec.Header().Get("Content-Encoding") != tc.enc || rec.Header().Get("Vary") != "Accept-Encoding" {
				t.Fatalf("%s mismatch: code=%d hdr=%v", tc.name, rec.Code, rec.Header())
			}
			if tc.want == http.StatusNotModified && rec.Body.Len() != 0 {
				t.Fatalf("%s expected empty 304 body, got %d bytes", tc.name, rec.Body.Len())
			}
		})
	}

	// HEAD in prod sets Content-Length to the negotiated representation size.
	headReq := httptest.NewRequest(http.MethodHead, "/app.wasm", nil)
	headReq.Header.Set("Accept-Encoding", "br")
	headRec := httptest.NewRecorder()
	prodHandler.ServeHTTP(headRec, headReq)
	if headRec.Code != http.StatusOK || headRec.Header().Get("Content-Length") != strconv.Itoa(len(brWasm)) || headRec.Header().Get("Content-Encoding") != "br" || headRec.Body.Len() != 0 {
		t.Fatalf("prod HEAD mismatch: code=%d hdr=%v len=%d", headRec.Code, headRec.Header(), headRec.Body.Len())
	}

	// Missing .br sidecar falls back to gzip when both are accepted.
	gzOnly := files
	gzOnly.Brotli = nil
	gzReq := httptest.NewRequest(http.MethodGet, "/app.wasm", nil)
	gzReq.Header.Set("Accept-Encoding", "br, gzip")
	gzRec := httptest.NewRecorder()
	NewHandlerWithMode(gzOnly, ModeProd).ServeHTTP(gzRec, gzReq)
	if gzRec.Header().Get("Content-Encoding") != "gzip" || gzRec.Header().Get("ETag") != etagGZ {
		t.Fatalf("expected gzip fallback when .br missing, hdr=%v", gzRec.Header())
	}
}
