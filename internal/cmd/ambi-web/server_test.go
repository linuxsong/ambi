//go:build !js

package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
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

func TestRenderIndexHTMLEscapesTitleAndPreloads(t *testing.T) {
	if got := string(RenderIndexHTML("Default")); !strings.Contains(got, `<link rel="modulepreload" href="./host.mjs">`) {
		t.Fatalf("RenderIndexHTML missing host.mjs modulepreload: %s", got)
	}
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
		if strings.Contains(htmlStr, `<link rel="preload"`) {
			t.Fatalf("mode=%s without hashed app.wasm must not emit fetch preload: %s", mode, htmlStr)
		}
		if !strings.Contains(htmlStr, `<script type="application/json" id="ambi-bundle-assets">`) {
			t.Fatalf("mode=%s missing #ambi-bundle-assets JSON: %s", mode, htmlStr)
		}
		if !strings.Contains(htmlStr, `src="./host.mjs"`) {
			t.Fatalf("mode=%s missing host.mjs module script: %s", mode, htmlStr)
		}
	}

	// Hashed prod bundle emits ordered modulepreload -> fetch preload -> JSON map -> script.
	hashedNames := map[string]string{
		"host.mjs":               "host.0123456789abcdef.mjs",
		"worker.mjs":             "worker.1111111111111111.mjs",
		"gpu_executor.mjs":       "gpu_executor.2222222222222222.mjs",
		"webgl2_executor.mjs":    "webgl2_executor.3333333333333333.mjs",
		"webgl2_shaders_gen.mjs": "webgl2_shaders_gen.4444444444444444.mjs",
		"wasm_exec.js":           "wasm_exec.5555555555555555.js",
		"app.wasm":               "app.6666666666666666.wasm",
	}
	prodHTML := string(RenderIndexHTMLWithAssets("Prod", ModeProd, hashedNames))
	idxMod := strings.Index(prodHTML, `<link rel="modulepreload" href="./host.0123456789abcdef.mjs">`)
	idxPre := strings.Index(prodHTML, `<link rel="preload" href="./app.6666666666666666.wasm" as="fetch">`)
	idxMap := strings.Index(prodHTML, `<script type="application/json" id="ambi-bundle-assets">`)
	idxHeadEnd := strings.Index(prodHTML, `</head>`)
	idxScript := strings.Index(prodHTML, `<script type="module" src="./host.0123456789abcdef.mjs"></script>`)
	if !(idxMod >= 0 && idxMod < idxPre && idxPre < idxMap && idxMap < idxHeadEnd && idxHeadEnd < idxScript) {
		t.Fatalf("unexpected prod HTML element order: mod=%d pre=%d map=%d headEnd=%d script=%d html=%s",
			idxMod, idxPre, idxMap, idxHeadEnd, idxScript, prodHTML)
	}
	// ModeDev with hashed names still must not emit app.wasm preload.
	devHashedHTML := string(RenderIndexHTMLWithAssets("Dev", ModeDev, hashedNames))
	if strings.Contains(devHashedHTML, `<link rel="preload"`) {
		t.Fatalf("ModeDev must not emit app.wasm preload even with hashed assetNames: %s", devHashedHTML)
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
	manifest, err := buildManifest(files, ModeProd)
	if err != nil {
		t.Fatal(err)
	}
	files.Manifest = manifest
	appFile := files.AssetNames["app.wasm"]

	// Unmanaged file, subdirectory, and symlink must survive cleanup untouched.
	if err := os.MkdirAll(filepath.Join(dir, "keepdir"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "keep.txt"), []byte("user"), 0o644); err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" {
		if err := os.Symlink("keep.txt", filepath.Join(dir, "app.wasm")); err != nil {
			t.Fatal(err)
		}
	}

	if err := WriteBundle(dir, files); err != nil {
		t.Fatalf("WriteBundle prod(gz+br) failed: %v", err)
	}
	for _, name := range []string{appFile, appFile + ".gz", appFile + ".br", manifestFilename} {
		if _, err := os.Stat(filepath.Join(dir, name)); err != nil {
			t.Fatalf("expected %s to exist: %v", name, err)
		}
	}

	// prod(gz+br) -> prod(-brotli=off): .br must be removed while .gz and manifest stay.
	files.Brotli = nil
	files.Manifest, err = buildManifest(files, ModeProd)
	if err != nil {
		t.Fatal(err)
	}
	if err := WriteBundle(dir, files); err != nil {
		t.Fatalf("WriteBundle prod(gz-only) failed: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, appFile+".br")); !os.IsNotExist(err) {
		t.Fatalf("expected stale %s.br to be removed, err=%v", appFile, err)
	}
	for _, name := range []string{appFile + ".gz", manifestFilename, "keep.txt", "keepdir"} {
		if _, err := os.Stat(filepath.Join(dir, name)); err != nil {
			t.Fatalf("expected %s to remain: %v", name, err)
		}
	}
	if runtime.GOOS != "windows" {
		info, err := os.Lstat(filepath.Join(dir, "app.wasm"))
		if err != nil || info.Mode()&os.ModeSymlink == 0 {
			t.Fatalf("expected managed-named symlink app.wasm to be skipped, info=%v err=%v", info, err)
		}
		if err := os.Remove(filepath.Join(dir, "app.wasm")); err != nil {
			t.Fatal(err)
		}
	}

	// prod(v1) -> prod(v2): old hashed app.wasm and .gz are replaced and pruned.
	filesV2 := AssembleBundleWithMode("Cleanup", ModeProd, []byte("// wasm_exec"), []byte{0x00, 0x61, 0x73, 0x6d, 0x02})
	filesV2.Manifest, err = buildManifest(filesV2, ModeProd)
	if err != nil {
		t.Fatal(err)
	}
	appFileV2 := filesV2.AssetNames["app.wasm"]
	if appFileV2 == appFile {
		t.Fatal("distinct wasm bytes must produce distinct hashed filename")
	}
	if err := WriteBundle(dir, filesV2); err != nil {
		t.Fatalf("WriteBundle prod(v2) failed: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, appFile)); !os.IsNotExist(err) {
		t.Fatalf("expected stale %s to be removed, err=%v", appFile, err)
	}
	if _, err := os.Stat(filepath.Join(dir, appFile+".gz")); !os.IsNotExist(err) {
		t.Fatalf("expected stale %s.gz to be removed, err=%v", appFile, err)
	}
	if _, err := os.Stat(filepath.Join(dir, appFileV2)); err != nil {
		t.Fatalf("expected %s to exist: %v", appFileV2, err)
	}

	// prod -> dev: all hashed files, sidecars, and manifest must be removed.
	devFiles := AssembleBundleWithMode("Cleanup", ModeDev, []byte("// wasm_exec"), []byte{0x00, 0x61, 0x73, 0x6d})
	if err := WriteBundle(dir, devFiles); err != nil {
		t.Fatalf("WriteBundle dev failed: %v", err)
	}
	for _, name := range []string{appFileV2, manifestFilename} {
		if _, err := os.Stat(filepath.Join(dir, name)); !os.IsNotExist(err) {
			t.Fatalf("expected stale %s to be removed in dev mode, err=%v", name, err)
		}
	}
	for _, name := range []string{"app.wasm", "keep.txt", "keepdir"} {
		if _, err := os.Stat(filepath.Join(dir, name)); err != nil {
			t.Fatalf("expected %s to exist after dev rebuild: %v", name, err)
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
	gzWasmAlt := []byte("fake-gzip-bytes-level-9")
	brWasm := []byte("fake-brotli")
	etagID := strongETag(rawWasm)
	etagGZ := strongETag(gzWasm)
	etagGZAlt := strongETag(gzWasmAlt)
	etagBR := strongETag(brWasm)
	if etagID == etagGZ || etagID == etagBR || etagGZ == etagBR || etagGZ == etagGZAlt {
		t.Fatalf("representation strong ETags must be distinct full SHA-256 digests: id=%s gz=%s gzAlt=%s br=%s", etagID, etagGZ, etagGZAlt, etagBR)
	}
	if len(etagID) != 66 || !strings.HasPrefix(etagID, `"`) || !strings.HasSuffix(etagID, `"`) {
		t.Fatalf("expected quoted 64-hex SHA-256 ETag, got %q", etagID)
	}

	files := AssembleBundleWithMode("RFC", ModeProd, []byte("// wasm_exec"), rawWasm)
	files.Gzip = map[string][]byte{"app.wasm": gzWasm}
	files.Brotli = map[string][]byte{"app.wasm": brWasm}
	manifest, err := buildManifest(files, ModeProd)
	if err != nil {
		t.Fatal(err)
	}
	files.Manifest = manifest
	appFile := files.AssetNames["app.wasm"]
	hostFile := files.AssetNames["host.mjs"]

	// Dev mode never upgrades to prod even when sidecars and hashed names are populated.
	devHandler := NewHandlerWithMode(files, ModeDev)
	devReq := httptest.NewRequest(http.MethodGet, "/"+appFile, nil)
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
	devHead := httptest.NewRequest(http.MethodHead, "/"+appFile, nil)
	devHeadRec := httptest.NewRecorder()
	devHandler.ServeHTTP(devHeadRec, devHead)
	if devHeadRec.Code != http.StatusOK || devHeadRec.Header().Get("Content-Length") != strconv.Itoa(len(rawWasm)) || devHeadRec.Body.Len() != 0 {
		t.Fatalf("dev HEAD mismatch: code=%d cl=%q len=%d", devHeadRec.Code, devHeadRec.Header().Get("Content-Length"), devHeadRec.Body.Len())
	}
	dev304 := httptest.NewRequest(http.MethodGet, "/"+appFile, nil)
	dev304.Header.Set("If-None-Match", "W/"+etagID)
	dev304Rec := httptest.NewRecorder()
	devHandler.ServeHTTP(dev304Rec, dev304)
	if dev304Rec.Code != http.StatusNotModified || dev304Rec.Body.Len() != 0 || dev304Rec.Header().Get("ETag") != etagID {
		t.Fatalf("dev 304 mismatch: code=%d hdr=%v len=%d", dev304Rec.Code, dev304Rec.Header(), dev304Rec.Body.Len())
	}

	// Prod mode negotiation, caching headers, manifest/unhashed 404, ETag, and 304.
	prodHandler := NewHandlerWithMode(files, ModeProd)

	for _, tc := range []struct {
		path   string
		wantCC string
		status int
	}{
		{"/", "public, no-cache", http.StatusOK},
		{"/index.html", "public, no-cache", http.StatusOK},
		{"/" + hostFile, "public, max-age=31536000, immutable", http.StatusOK},
		{"/" + appFile, "public, max-age=31536000, immutable", http.StatusOK},
		{"/host.mjs", "", http.StatusNotFound},
		{"/app.wasm", "", http.StatusNotFound},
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

	// Forged 16-hex filename not matching raw SHA-256 downgrades Cache-Control at source.
	forged := files
	forged.AssetNames = map[string]string{"app.wasm": "app.0000000000000000.wasm"}
	forgedReq := httptest.NewRequest(http.MethodGet, "/app.0000000000000000.wasm", nil)
	forgedRec := httptest.NewRecorder()
	NewHandlerWithMode(forged, ModeProd).ServeHTTP(forgedRec, forgedReq)
	if forgedRec.Code != http.StatusOK || forgedRec.Header().Get("Cache-Control") != "public, no-cache" {
		t.Fatalf("forged hashed filename must not be immutable: code=%d hdr=%v", forgedRec.Code, forgedRec.Header())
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
			req := httptest.NewRequest(http.MethodGet, "/"+appFile, nil)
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
			req := httptest.NewRequest(http.MethodGet, "/"+appFile, nil)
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
	headReq := httptest.NewRequest(http.MethodHead, "/"+appFile, nil)
	headReq.Header.Set("Accept-Encoding", "br")
	headRec := httptest.NewRecorder()
	prodHandler.ServeHTTP(headRec, headReq)
	if headRec.Code != http.StatusOK || headRec.Header().Get("Content-Length") != strconv.Itoa(len(brWasm)) || headRec.Header().Get("Content-Encoding") != "br" || headRec.Body.Len() != 0 {
		t.Fatalf("prod HEAD mismatch: code=%d hdr=%v len=%d", headRec.Code, headRec.Header(), headRec.Body.Len())
	}

	// Missing .br sidecar falls back to gzip when both are accepted.
	gzOnly := files
	gzOnly.Brotli = nil
	gzReq := httptest.NewRequest(http.MethodGet, "/"+appFile, nil)
	gzReq.Header.Set("Accept-Encoding", "br, gzip")
	gzRec := httptest.NewRecorder()
	NewHandlerWithMode(gzOnly, ModeProd).ServeHTTP(gzRec, gzReq)
	if gzRec.Header().Get("Content-Encoding") != "gzip" || gzRec.Header().Get("ETag") != etagGZ {
		t.Fatalf("expected gzip fallback when .br missing, hdr=%v", gzRec.Header())
	}

	// Same raw bytes compressed differently must produce a distinct strong ETag.
	gzAlt := files
	gzAlt.Brotli = nil
	gzAlt.Gzip = map[string][]byte{"app.wasm": gzWasmAlt}
	gzAltReq := httptest.NewRequest(http.MethodGet, "/"+appFile, nil)
	gzAltReq.Header.Set("Accept-Encoding", "gzip")
	gzAltReq.Header.Set("If-None-Match", etagGZ)
	gzAltRec := httptest.NewRecorder()
	NewHandlerWithMode(gzAlt, ModeProd).ServeHTTP(gzAltRec, gzAltReq)
	if gzAltRec.Code != http.StatusOK || gzAltRec.Header().Get("ETag") != etagGZAlt {
		t.Fatalf("distinct gzip representation must not match stale ETag: code=%d hdr=%v", gzAltRec.Code, gzAltRec.Header())
	}
}

func TestParseAcceptEncodingAndQValueRFC9110(t *testing.T) {
	qCases := []struct {
		raw   string
		want  float64
		valid bool
	}{
		{"0", 0, true},
		{"1", 1, true},
		{"0.", 0, true},
		{"1.", 1, true},
		{"0.5", 0.5, true},
		{"0.123", 0.123, true},
		{"1.0", 1, true},
		{"1.000", 1, true},
		{"", 0, false},
		{"01", 0, false},
		{"00.9", 0, false},
		{"0.1234", 0, false},
		{"1.001", 0, false},
		{"1.0000", 0, false},
		{"-0.5", 0, false},
		{"+0.5", 0, false},
		{"2", 0, false},
		{"abc", 0, false},
	}
	for _, tc := range qCases {
		got, ok := parseQValue(tc.raw)
		if ok != tc.valid || (ok && got != tc.want) {
			t.Fatalf("parseQValue(%q) = (%v, %v), want (%v, %v)", tc.raw, got, ok, tc.want, tc.valid)
		}
	}

	// Duplicate q= parameters on a single coding item must be rejected.
	if _, _, ok := parseEncodingItem("br;q=0.5;q=0.9"); ok {
		t.Fatal("expected duplicate q= parameters to be rejected")
	}
	if _, _, ok := parseEncodingItem("gzip;q=0.8;Q=0.2"); ok {
		t.Fatal("expected case-insensitive duplicate Q= parameters to be rejected")
	}
	explicit, _, _ := parseAcceptEncoding([]string{"br;q=0.5;q=0.9, gzip;q=0.7"})
	if _, hasBR := explicit["br"]; hasBR || explicit["gzip"] != 0.7 {
		t.Fatalf("unexpected parsed map with duplicate q=: %v", explicit)
	}
}

func TestSplitETagListNoBackslashEscape(t *testing.T) {
	// Per RFC 9110, '\' inside quoted-string etagc is literal, not an escape.
	got := splitETagList(`"abc\", "def", W/"ghi"`)
	want := []string{`"abc\"`, ` "def"`, ` W/"ghi"`}
	if len(got) != len(want) {
		t.Fatalf("splitETagList len=%d (%q), want %d (%q)", len(got), got, len(want), want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("splitETagList[%d] = %q, want %q", i, got[i], want[i])
		}
	}
	if !matchIfNoneMatch([]string{`"abc\", "target-etag"`}, `"target-etag"`) {
		t.Fatal("expected backslash before closing quote not to swallow following ETag")
	}
}

func TestContentHashNamingWriteAndLoadValidation(t *testing.T) {
	// Naming helper edge cases.
	sum := sha256.Sum256([]byte("payload"))
	hexStr := hex.EncodeToString(sum[:])
	if got := hashedFilenameFromSum("index.html", sum); got != "index.html" {
		t.Fatalf("index.html must not be hashed, got %q", got)
	}
	if stem, ext := splitAssetName("noext"); stem != "noext" || ext != "" {
		t.Fatalf("splitAssetName(noext) = (%q, %q)", stem, ext)
	}
	if isLowerHex("") || isLowerHex("0123ABCDEF") || isLowerHex("zzzz") || !isLowerHex("0123456789abcdef") {
		t.Fatal("isLowerHex returned unexpected result")
	}
	wantApp := "app." + hexStr[:16] + ".wasm"
	if got := hashedFilenameFromSum("app.wasm", sum); got != wantApp {
		t.Fatalf("hashedFilenameFromSum = %q, want %q", got, wantApp)
	}
	if isHashedAssetFilename("index.html", "index.0123456789abcdef.html") ||
		isHashedAssetFilename("app.wasm", "app.1234.wasm") ||
		isHashedAssetFilename("app.wasm", "other.0123456789abcdef.wasm") ||
		isHashedAssetFilename("app.wasm", "app.0123456789ABCDEF.wasm") ||
		!isHashedAssetFilename("app.wasm", wantApp) {
		t.Fatal("isHashedAssetFilename returned unexpected result")
	}
	if !isManagedBundleFilename(manifestFilename) ||
		!isManagedBundleFilename(wantApp+".gz") ||
		!isManagedBundleFilename(wantApp+".br") ||
		isManagedBundleFilename("README.md") ||
		isManagedBundleFilename("app.NOTHEX0123456789.wasm") {
		t.Fatal("isManagedBundleFilename returned unexpected result")
	}

	// WriteBundle pre-write validation must fail without creating or writing files.
	badDir := filepath.Join(t.TempDir(), "should-not-exist")
	base := AssembleBundleWithMode("Val", ModeProd, []byte("// exec"), []byte{0x00, 0x61, 0x73, 0x6d})
	base.Manifest = nil
	if err := WriteBundle(badDir, base); err == nil || !strings.Contains(err.Error(), "requires non-empty bundle-manifest.json") {
		t.Fatalf("expected missing manifest error, got %v", err)
	}
	if _, err := os.Stat(badDir); !os.IsNotExist(err) {
		t.Fatalf("WriteBundle must not touch disk when validation fails, err=%v", err)
	}
	badName := AssembleBundle("Val", []byte("// exec"), []byte{0x00, 0x61, 0x73, 0x6d})
	badName.AssetNames = map[string]string{"app.wasm": "../evil.wasm"}
	if err := WriteBundle(badDir, badName); err == nil || !strings.Contains(err.Error(), "invalid bundle filename") {
		t.Fatalf("expected invalid filename error, got %v", err)
	}
	emptyAsset := AssembleBundle("Val", []byte("// exec"), nil)
	if err := WriteBundle(badDir, emptyAsset); err == nil || !strings.Contains(err.Error(), "empty bundle asset") {
		t.Fatalf("expected empty asset error, got %v", err)
	}
	dupName := AssembleBundle("Val", []byte("// exec"), []byte{0x00, 0x61, 0x73, 0x6d})
	dupName.AssetNames = map[string]string{"app.wasm": "host.mjs"}
	if err := WriteBundle(badDir, dupName); err == nil || !strings.Contains(err.Error(), "invalid bundle filename") {
		t.Fatalf("expected mismatched asset filename error, got %v", err)
	}

	// Valid prod bundle round-trips via WriteBundle -> LoadBundle with Manifest preserved.
	makeProdDir := func(t *testing.T) (string, BundleFiles, bundleManifest) {
		t.Helper()
		dir := t.TempDir()
		f := AssembleBundleWithMode("Load", ModeProd, []byte("// exec"), []byte{0x00, 0x61, 0x73, 0x6d, 0x01})
		f.Gzip = map[string][]byte{"app.wasm": []byte("gz-bytes")}
		f.Brotli = map[string][]byte{"app.wasm": []byte("br-bytes")}
		mBytes, err := buildManifest(f, ModeProd)
		if err != nil {
			t.Fatal(err)
		}
		f.Manifest = mBytes
		if err := WriteBundle(dir, f); err != nil {
			t.Fatal(err)
		}
		var m bundleManifest
		if err := json.Unmarshal(mBytes, &m); err != nil {
			t.Fatal(err)
		}
		return dir, f, m
	}

	dir, prodFiles, prodManifest := makeProdDir(t)
	loaded, err := LoadBundle(dir)
	if err != nil {
		t.Fatalf("LoadBundle(valid prod) failed: %v", err)
	}
	if !bytes.Equal(loaded.Manifest, prodFiles.Manifest) {
		t.Fatal("LoadBundle must populate BundleFiles.Manifest")
	}
	if loaded.AssetNames["app.wasm"] != prodFiles.AssetNames["app.wasm"] {
		t.Fatalf("AssetNames mismatch: got %q want %q", loaded.AssetNames["app.wasm"], prodFiles.AssetNames["app.wasm"])
	}
	if !bytes.Equal(loaded.Gzip["app.wasm"], prodFiles.Gzip["app.wasm"]) || !bytes.Equal(loaded.Brotli["app.wasm"], prodFiles.Brotli["app.wasm"]) {
		t.Fatal("LoadBundle sidecars mismatch")
	}

	// Non-ErrNotExist error on bundle-manifest.json must fail instead of falling back.
	dirErr := t.TempDir()
	devFiles := AssembleBundle("Dev", []byte("// exec"), []byte{0x00, 0x61, 0x73, 0x6d})
	if err := WriteBundle(dirErr, devFiles); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(dirErr, manifestFilename), 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadBundle(dirErr); err == nil || !strings.Contains(err.Error(), "read bundle-manifest.json") {
		t.Fatalf("LoadBundle(manifest dir) = %v, want read error", err)
	}

	// Table of manifest tampering failures.
	mutCases := []struct {
		name    string
		mutate  func(t *testing.T, d string, m *bundleManifest) []byte
		wantErr string
	}{
		{
			name:    "empty_manifest",
			mutate:  func(_ *testing.T, _ string, _ *bundleManifest) []byte { return nil },
			wantErr: "empty bundle-manifest.json",
		},
		{
			name:    "invalid_json",
			mutate:  func(_ *testing.T, _ string, _ *bundleManifest) []byte { return []byte("{bad") },
			wantErr: "parse bundle-manifest.json",
		},
		{
			name: "wrong_mode",
			mutate: func(_ *testing.T, _ string, m *bundleManifest) []byte {
				m.Mode = ModeDev
				b, _ := json.Marshal(m)
				return b
			},
			wantErr: "unsupported manifest mode",
		},
		{
			name: "wrong_asset_count",
			mutate: func(_ *testing.T, _ string, m *bundleManifest) []byte {
				m.Assets = m.Assets[:7]
				b, _ := json.Marshal(m)
				return b
			},
			wantErr: "expected 8",
		},
		{
			name: "unknown_asset",
			mutate: func(_ *testing.T, _ string, m *bundleManifest) []byte {
				m.Assets[7].Name = "unknown.js"
				b, _ := json.Marshal(m)
				return b
			},
			wantErr: "unknown manifest asset",
		},
		{
			name: "duplicate_asset",
			mutate: func(_ *testing.T, _ string, m *bundleManifest) []byte {
				m.Assets[7].Name = "host.mjs"
				b, _ := json.Marshal(m)
				return b
			},
			wantErr: "duplicate manifest asset",
		},
		{
			name: "invalid_filename",
			mutate: func(_ *testing.T, _ string, m *bundleManifest) []byte {
				m.Assets[7].File = "../app.wasm"
				b, _ := json.Marshal(m)
				return b
			},
			wantErr: "invalid manifest filename",
		},
		{
			name: "hashed_flag_mismatch",
			mutate: func(_ *testing.T, _ string, m *bundleManifest) []byte {
				m.Assets[7].Hashed = false
				b, _ := json.Marshal(m)
				return b
			},
			wantErr: "hashed=false mismatch",
		},
		{
			name: "missing_file",
			mutate: func(t *testing.T, d string, m *bundleManifest) []byte {
				t.Helper()
				if err := os.Remove(filepath.Join(d, m.Assets[7].File)); err != nil {
					t.Fatal(err)
				}
				b, _ := json.Marshal(m)
				return b
			},
			wantErr: "read app.",
		},
		{
			name: "empty_file",
			mutate: func(t *testing.T, d string, m *bundleManifest) []byte {
				t.Helper()
				if err := os.WriteFile(filepath.Join(d, m.Assets[7].File), nil, 0o644); err != nil {
					t.Fatal(err)
				}
				b, _ := json.Marshal(m)
				return b
			},
			wantErr: "empty bundle asset",
		},
		{
			name: "raw_size_mismatch",
			mutate: func(_ *testing.T, _ string, m *bundleManifest) []byte {
				m.Assets[7].RawBytes++
				b, _ := json.Marshal(m)
				return b
			},
			wantErr: "manifest expects",
		},
		{
			name: "sha256_mismatch",
			mutate: func(_ *testing.T, _ string, m *bundleManifest) []byte {
				m.Assets[7].SHA256 = strings.Repeat("0", 64)
				b, _ := json.Marshal(m)
				return b
			},
			wantErr: "sha256=",
		},
		{
			name: "filename_hash_mismatch",
			mutate: func(t *testing.T, d string, m *bundleManifest) []byte {
				t.Helper()
				orig := m.Assets[7].File
				wrong := "app.0000000000000000.wasm"
				if err := os.Rename(filepath.Join(d, orig), filepath.Join(d, wrong)); err != nil {
					t.Fatal(err)
				}
				m.Assets[7].File = wrong
				b, _ := json.Marshal(m)
				return b
			},
			wantErr: "does not match content hash",
		},
		{
			name: "negative_sidecar_size",
			mutate: func(_ *testing.T, _ string, m *bundleManifest) []byte {
				m.Assets[7].GzipBytes = -1
				b, _ := json.Marshal(m)
				return b
			},
			wantErr: "negative sidecar size",
		},
		{
			name: "missing_declared_sidecar",
			mutate: func(t *testing.T, d string, m *bundleManifest) []byte {
				t.Helper()
				if err := os.Remove(filepath.Join(d, m.Assets[7].File+".gz")); err != nil {
					t.Fatal(err)
				}
				b, _ := json.Marshal(m)
				return b
			},
			wantErr: "missing sidecar",
		},
		{
			name: "undeclared_sidecar_in_manifest",
			mutate: func(_ *testing.T, _ string, m *bundleManifest) []byte {
				m.Assets[7].GzipBytes = 0
				b, _ := json.Marshal(m)
				return b
			},
			wantErr: "unexpected sidecar",
		},
		{
			name: "sidecar_size_mismatch",
			mutate: func(_ *testing.T, _ string, m *bundleManifest) []byte {
				m.Assets[7].BrotliBytes += 5
				b, _ := json.Marshal(m)
				return b
			},
			wantErr: "sidecar ",
		},
	}

	for _, tc := range mutCases {
		t.Run(tc.name, func(t *testing.T) {
			d, _, m := makeProdDir(t)
			raw := tc.mutate(t, d, &m)
			if err := os.WriteFile(filepath.Join(d, manifestFilename), raw, 0o644); err != nil {
				t.Fatal(err)
			}
			if _, err := LoadBundle(d); err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("%s: LoadBundle err=%v, want substring %q", tc.name, err, tc.wantErr)
			}
		})
	}
	_ = prodManifest

	// WriteBundle must refuse to overwrite symlink or directory targets without modifying external files.
	outsidePath := filepath.Join(t.TempDir(), "outside.txt")
	if err := os.WriteFile(outsidePath, []byte("untouched"), 0o644); err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" {
		symDir := t.TempDir()
		if err := os.Symlink(outsidePath, filepath.Join(symDir, "app.wasm")); err != nil {
			t.Fatal(err)
		}
		if err := WriteBundle(symDir, AssembleBundle("Sym", []byte("// exec"), []byte{0x00, 0x61, 0x73, 0x6d})); err == nil || !strings.Contains(err.Error(), "refusing to overwrite non-regular asset app.wasm") {
			t.Fatalf("WriteBundle(symlink target) = %v, want non-regular refusal", err)
		}
		if got, _ := os.ReadFile(outsidePath); string(got) != "untouched" {
			t.Fatalf("external symlink target was modified: %q", got)
		}
		if _, err := os.Stat(filepath.Join(symDir, "index.html")); !os.IsNotExist(err) {
			t.Fatalf("WriteBundle must fail before writing any earlier asset, err=%v", err)
		}
	}
	dirTarget := t.TempDir()
	if err := os.Mkdir(filepath.Join(dirTarget, "app.wasm"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := WriteBundle(dirTarget, AssembleBundle("Dir", []byte("// exec"), []byte{0x00, 0x61, 0x73, 0x6d})); err == nil || !strings.Contains(err.Error(), "refusing to overwrite non-regular asset app.wasm") {
		t.Fatalf("WriteBundle(dir target) = %v, want non-regular refusal", err)
	}
}
