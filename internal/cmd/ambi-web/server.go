//go:build !js

package main

import (
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/linuxsong/ambi/internal/gpu/browser"
	platweb "github.com/linuxsong/ambi/internal/platform/web"
)

// BundleMode controls build optimization, sidecar compression, and HTTP semantics.
type BundleMode string

const (
	// ModeDev skips wasm-opt and sidecar compression and serves identity with no-store.
	ModeDev BundleMode = "dev"
	// ModeProd enables wasm-opt/compression defaults, manifest emission, and RFC 9110 negotiation.
	ModeProd BundleMode = "prod"

	manifestFilename = "bundle-manifest.json"
)

func parseBundleMode(raw string) (BundleMode, error) {
	switch BundleMode(strings.ToLower(strings.TrimSpace(raw))) {
	case ModeDev:
		return ModeDev, nil
	case ModeProd:
		return ModeProd, nil
	default:
		return "", fmt.Errorf("ambi-web: invalid mode %q (expected dev or prod)", raw)
	}
}

// BundleFiles holds the eight zero-dependency static assets emitted by ambi-web
// along with optional precompressed sidecars and production manifest JSON.
type BundleFiles struct {
	IndexHTML        []byte
	HostJS           []byte
	WorkerJS         []byte
	GPUExecutorJS    []byte
	WebGL2ExecutorJS []byte
	WebGL2ShadersJS  []byte
	WasmExecJS       []byte
	AppWasm          []byte

	Gzip     map[string][]byte
	Brotli   map[string][]byte
	Manifest []byte
}

type bundleAssetDef struct {
	name        string
	contentType string
	get         func(b *BundleFiles) []byte
	set         func(b *BundleFiles, data []byte)
}

var bundleAssetDefs = []bundleAssetDef{
	{
		name:        "index.html",
		contentType: "text/html; charset=utf-8",
		get:         func(b *BundleFiles) []byte { return b.IndexHTML },
		set:         func(b *BundleFiles, d []byte) { b.IndexHTML = d },
	},
	{
		name:        "host.mjs",
		contentType: "text/javascript; charset=utf-8",
		get:         func(b *BundleFiles) []byte { return b.HostJS },
		set:         func(b *BundleFiles, d []byte) { b.HostJS = d },
	},
	{
		name:        "worker.mjs",
		contentType: "text/javascript; charset=utf-8",
		get:         func(b *BundleFiles) []byte { return b.WorkerJS },
		set:         func(b *BundleFiles, d []byte) { b.WorkerJS = d },
	},
	{
		name:        "gpu_executor.mjs",
		contentType: "text/javascript; charset=utf-8",
		get:         func(b *BundleFiles) []byte { return b.GPUExecutorJS },
		set:         func(b *BundleFiles, d []byte) { b.GPUExecutorJS = d },
	},
	{
		name:        "webgl2_executor.mjs",
		contentType: "text/javascript; charset=utf-8",
		get:         func(b *BundleFiles) []byte { return b.WebGL2ExecutorJS },
		set:         func(b *BundleFiles, d []byte) { b.WebGL2ExecutorJS = d },
	},
	{
		name:        "webgl2_shaders_gen.mjs",
		contentType: "text/javascript; charset=utf-8",
		get:         func(b *BundleFiles) []byte { return b.WebGL2ShadersJS },
		set:         func(b *BundleFiles, d []byte) { b.WebGL2ShadersJS = d },
	},
	{
		name:        "wasm_exec.js",
		contentType: "text/javascript; charset=utf-8",
		get:         func(b *BundleFiles) []byte { return b.WasmExecJS },
		set:         func(b *BundleFiles, d []byte) { b.WasmExecJS = d },
	},
	{
		name:        "app.wasm",
		contentType: "application/wasm",
		get:         func(b *BundleFiles) []byte { return b.AppWasm },
		set:         func(b *BundleFiles, d []byte) { b.AppWasm = d },
	},
}

type manifestAsset struct {
	Name        string `json:"name"`
	RawBytes    int    `json:"rawBytes"`
	GzipBytes   int    `json:"gzipBytes,omitempty"`
	BrotliBytes int    `json:"brotliBytes,omitempty"`
	SHA256      string `json:"sha256"`
}

type bundleManifest struct {
	Mode   BundleMode      `json:"mode"`
	Assets []manifestAsset `json:"assets"`
}

// LocateWasmExec locates Go's wasm_exec.js beneath the provided GOROOT without
// calling the deprecated runtime.GOROOT().
func LocateWasmExec(goroot string) (string, error) {
	if goroot == "" {
		return "", errors.New("ambi-web: empty GOROOT")
	}
	candidates := []string{
		filepath.Join(goroot, "lib", "wasm", "wasm_exec.js"),
		filepath.Join(goroot, "misc", "wasm", "wasm_exec.js"),
	}
	for _, path := range candidates {
		info, err := os.Stat(path)
		if err == nil && !info.IsDir() {
			return path, nil
		}
	}
	return "", fmt.Errorf("ambi-web: wasm_exec.js not found under %s", goroot)
}

// RenderIndexHTML builds the minimal HTML entrypoint in ModeDev.
func RenderIndexHTML(title string) []byte {
	return RenderIndexHTMLWithMode(title, ModeDev)
}

// RenderIndexHTMLWithMode builds the minimal HTML entrypoint loading ./host.mjs.
// In stage 7A both modes emit only modulepreload for ./host.mjs (no app.wasm
// preload yet, avoiding unused-preload warnings and duplicate fetches).
func RenderIndexHTMLWithMode(title string, _ BundleMode) []byte {
	if title == "" {
		title = "ambi"
	}
	escaped := html.EscapeString(title)
	doc := fmt.Sprintf(`<!doctype html>
<html lang="en">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<title>%s</title>
<link rel="modulepreload" href="./host.mjs">
<style>
html, body {
  margin: 0;
  padding: 0;
  width: 100%%;
  height: 100%%;
  overflow: hidden;
  background: #111;
}
</style>
</head>
<body>
<script type="module" src="./host.mjs"></script>
</body>
</html>
`, escaped)
	return []byte(doc)
}

// AssembleBundle constructs a BundleFiles from embedded JS modules plus
// caller-supplied wasm_exec.js and compiled app.wasm bytes in ModeDev.
func AssembleBundle(title string, wasmExecJS, appWasm []byte) BundleFiles {
	return AssembleBundleWithMode(title, ModeDev, wasmExecJS, appWasm)
}

// AssembleBundleWithMode constructs a BundleFiles for the given BundleMode.
func AssembleBundleWithMode(title string, mode BundleMode, wasmExecJS, appWasm []byte) BundleFiles {
	return BundleFiles{
		IndexHTML:        RenderIndexHTMLWithMode(title, mode),
		HostJS:           []byte(platweb.HostJS),
		WorkerJS:         []byte(platweb.WorkerJS),
		GPUExecutorJS:    []byte(browser.ExecutorJS),
		WebGL2ExecutorJS: []byte(browser.WebGL2ExecutorJS),
		WebGL2ShadersJS:  []byte(browser.WebGL2ShadersJS),
		WasmExecJS:       wasmExecJS,
		AppWasm:          appWasm,
	}
}

func buildManifest(files BundleFiles, mode BundleMode) ([]byte, error) {
	assets := make([]manifestAsset, 0, len(bundleAssetDefs))
	for _, def := range bundleAssetDefs {
		raw := def.get(&files)
		sum := sha256.Sum256(raw)
		assets = append(assets, manifestAsset{
			Name:        def.name,
			RawBytes:    len(raw),
			GzipBytes:   len(files.Gzip[def.name]),
			BrotliBytes: len(files.Brotli[def.name]),
			SHA256:      hex.EncodeToString(sum[:]),
		})
	}
	data, err := json.MarshalIndent(bundleManifest{Mode: mode, Assets: assets}, "", "  ")
	if err != nil {
		return nil, err
	}
	return append(data, '\n'), nil
}

func gzipBytes(raw []byte) ([]byte, error) {
	var buf bytes.Buffer
	zw, err := gzip.NewWriterLevel(&buf, gzip.BestCompression)
	if err != nil {
		return nil, err
	}
	if _, err := zw.Write(raw); err != nil {
		_ = zw.Close()
		return nil, err
	}
	if err := zw.Close(); err != nil {
		return nil, err
	}
	if buf.Len() == 0 {
		return nil, errors.New("ambi-web: gzip produced empty output")
	}
	return buf.Bytes(), nil
}

func writeOrRemove(path string, data []byte) error {
	if len(data) > 0 {
		return os.WriteFile(path, data, 0o644)
	}
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

// WriteBundle writes all eight static assets into dir and reconciles every
// .gz/.br sidecar plus bundle-manifest.json across both dev and prod modes:
// non-empty bytes are written, empty bytes remove any stale file on disk.
func WriteBundle(dir string, files BundleFiles) error {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	for _, def := range bundleAssetDefs {
		raw := def.get(&files)
		if len(raw) == 0 {
			return fmt.Errorf("ambi-web: empty bundle asset %s", def.name)
		}
		if err := os.WriteFile(filepath.Join(dir, def.name), raw, 0o644); err != nil {
			return err
		}
		if err := writeOrRemove(filepath.Join(dir, def.name+".gz"), files.Gzip[def.name]); err != nil {
			return err
		}
		if err := writeOrRemove(filepath.Join(dir, def.name+".br"), files.Brotli[def.name]); err != nil {
			return err
		}
	}
	return writeOrRemove(filepath.Join(dir, manifestFilename), files.Manifest)
}

func readOptionalSidecar(dir, name string) ([]byte, error) {
	data, err := os.ReadFile(filepath.Join(dir, name))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("ambi-web: read %s: %w", name, err)
	}
	if len(data) == 0 {
		return nil, fmt.Errorf("ambi-web: empty bundle asset %s", name)
	}
	return data, nil
}

// LoadBundle reads all eight static assets and any present .gz/.br sidecars
// from dir. Existing zero-byte primary assets or sidecars return an error.
func LoadBundle(dir string) (BundleFiles, error) {
	var files BundleFiles
	for _, def := range bundleAssetDefs {
		data, err := os.ReadFile(filepath.Join(dir, def.name))
		if err != nil {
			return BundleFiles{}, fmt.Errorf("ambi-web: read %s: %w", def.name, err)
		}
		if len(data) == 0 {
			return BundleFiles{}, fmt.Errorf("ambi-web: empty bundle asset %s", def.name)
		}
		def.set(&files, data)

		gz, err := readOptionalSidecar(dir, def.name+".gz")
		if err != nil {
			return BundleFiles{}, err
		}
		if len(gz) > 0 {
			if files.Gzip == nil {
				files.Gzip = make(map[string][]byte)
			}
			files.Gzip[def.name] = gz
		}

		br, err := readOptionalSidecar(dir, def.name+".br")
		if err != nil {
			return BundleFiles{}, err
		}
		if len(br) > 0 {
			if files.Brotli == nil {
				files.Brotli = make(map[string][]byte)
			}
			files.Brotli[def.name] = br
		}
	}
	return files, nil
}

type encodedRep struct {
	encoding string
	etag     string
	data     []byte
}

type assetRoute struct {
	contentType  string
	cacheControl string
	identity     encodedRep
	gzip         encodedRep
	br           encodedRep
}

func strongETag(data []byte) string {
	sum := sha256.Sum256(data)
	return `"` + hex.EncodeToString(sum[:]) + `"`
}

func buildAssetRoute(def bundleAssetDef, files BundleFiles, mode BundleMode) assetRoute {
	raw := def.get(&files)
	cc := "no-store"
	if mode == ModeProd {
		// Stage 5B-1 serves unhashed fixed URLs; revalidate via strong representation ETag
		// until stage 5B-2 introduces content-hashed filenames for immutable caching (D2932).
		cc = "public, no-cache"
	}

	route := assetRoute{
		contentType:  def.contentType,
		cacheControl: cc,
		identity: encodedRep{
			etag: strongETag(raw),
			data: raw,
		},
	}
	if mode == ModeProd {
		if gz := files.Gzip[def.name]; len(gz) > 0 {
			route.gzip = encodedRep{
				encoding: "gzip",
				etag:     strongETag(gz),
				data:     gz,
			}
		}
		if br := files.Brotli[def.name]; len(br) > 0 {
			route.br = encodedRep{
				encoding: "br",
				etag:     strongETag(br),
				data:     br,
			}
		}
	}
	return route
}

func (rt *assetRoute) selectRepresentation(mode BundleMode, acceptEncoding []string) encodedRep {
	if mode != ModeProd {
		return rt.identity
	}
	qMap, hasWildcard, wildcardQ := parseAcceptEncoding(acceptEncoding)
	score := func(name string, defaultQ float64) float64 {
		if q, ok := qMap[name]; ok {
			return q
		}
		if hasWildcard {
			return wildcardQ
		}
		return defaultQ
	}

	// Deterministic priority on ties: br > gzip > identity.
	// Implicit identity acts only as a fallback when no encoded candidate is
	// explicitly accepted (unless identity or * is listed explicitly).
	candidates := []struct {
		rep encodedRep
		q   float64
	}{
		{rep: rt.br, q: score("br", 0)},
		{rep: rt.gzip, q: score("gzip", 0)},
		{rep: rt.identity, q: score("identity", 0)},
	}
	bestQ := 0.0
	var chosen *encodedRep
	for i := range candidates {
		c := &candidates[i]
		if len(c.rep.data) == 0 || c.q <= 0 {
			continue
		}
		if chosen == nil || c.q > bestQ {
			bestQ = c.q
			chosen = &c.rep
		}
	}
	if chosen != nil {
		return *chosen
	}
	// When all codings (including identity) are explicitly rejected with q=0,
	// deterministically fall back to identity for static bundle availability.
	return rt.identity
}

func parseAcceptEncoding(headers []string) (explicit map[string]float64, hasWildcard bool, wildcardQ float64) {
	for _, hdr := range headers {
		for rawItem := range strings.SplitSeq(hdr, ",") {
			name, q, ok := parseEncodingItem(rawItem)
			if !ok {
				continue
			}
			if name == "*" {
				hasWildcard = true
				wildcardQ = q
				continue
			}
			if explicit == nil {
				explicit = make(map[string]float64)
			}
			explicit[name] = q
		}
	}
	return explicit, hasWildcard, wildcardQ
}

func parseEncodingItem(raw string) (name string, q float64, ok bool) {
	parts := strings.Split(raw, ";")
	name = strings.ToLower(strings.TrimSpace(parts[0]))
	if name == "" {
		return "", 0, false
	}
	q = 1.0
	qSeen := false
	for _, param := range parts[1:] {
		k, v, hasEq := strings.Cut(param, "=")
		if !hasEq || strings.ToLower(strings.TrimSpace(k)) != "q" {
			continue
		}
		if qSeen {
			return "", 0, false
		}
		qSeen = true
		parsed, valid := parseQValue(strings.TrimSpace(v))
		if !valid {
			return "", 0, false
		}
		q = parsed
	}
	return name, q, true
}

// parseQValue strictly enforces RFC 9110 Section 12.4.2:
// qvalue = ( "0" [ "." 0*3DIGIT ] ) / ( "1" [ "." 0*3("0") ] ).
func parseQValue(s string) (float64, bool) {
	switch s {
	case "0":
		return 0, true
	case "1":
		return 1, true
	}
	if len(s) < 2 || len(s) > 5 || s[1] != '.' {
		return 0, false
	}
	switch s[0] {
	case '0':
		for i := 2; i < len(s); i++ {
			if s[i] < '0' || s[i] > '9' {
				return 0, false
			}
		}
		v, err := strconv.ParseFloat(s, 64)
		if err != nil {
			return 0, false
		}
		return v, true
	case '1':
		for i := 2; i < len(s); i++ {
			if s[i] != '0' {
				return 0, false
			}
		}
		return 1, true
	default:
		return 0, false
	}
}

func matchIfNoneMatch(headers []string, etag string) bool {
	for _, hdr := range headers {
		for _, rawTok := range splitETagList(hdr) {
			tok := strings.TrimSpace(rawTok)
			if tok == "" {
				continue
			}
			if tok == "*" {
				return true
			}
			if strings.TrimPrefix(tok, "W/") == etag {
				return true
			}
		}
	}
	return false
}

// splitETagList splits comma-separated entity-tags per RFC 9110 Section 8.8.3,
// where quoted etagc characters have no backslash escape semantics.
func splitETagList(hdr string) []string {
	var out []string
	start := 0
	inQuote := false
	for i := range len(hdr) {
		switch hdr[i] {
		case '"':
			inQuote = !inQuote
		case ',':
			if !inQuote {
				out = append(out, hdr[start:i])
				start = i + 1
			}
		}
	}
	out = append(out, hdr[start:])
	return out
}

// NewHandler serves the eight static bundle assets in ModeDev.
func NewHandler(files BundleFiles) http.Handler {
	return NewHandlerWithMode(files, ModeDev)
}

// NewHandlerWithMode serves "/" and the eight static bundle assets according to
// mode (bundle-manifest.json and all other paths return 404).
func NewHandlerWithMode(files BundleFiles, mode BundleMode) http.Handler {
	routes := make(map[string]assetRoute, len(bundleAssetDefs)+1)
	for _, def := range bundleAssetDefs {
		rt := buildAssetRoute(def, files, mode)
		routes["/"+def.name] = rt
		if def.name == "index.html" {
			routes["/"] = rt
		}
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		rt, ok := routes[r.URL.Path]
		if !ok {
			http.NotFound(w, r)
			return
		}
		rep := rt.selectRepresentation(mode, r.Header.Values("Accept-Encoding"))
		h := w.Header()
		h.Set("ETag", rep.etag)
		h.Set("Cache-Control", rt.cacheControl)
		if mode == ModeProd {
			h.Set("Vary", "Accept-Encoding")
		}
		if rep.encoding != "" {
			h.Set("Content-Encoding", rep.encoding)
		}
		if matchIfNoneMatch(r.Header.Values("If-None-Match"), rep.etag) {
			w.WriteHeader(http.StatusNotModified)
			return
		}
		h.Set("Content-Type", rt.contentType)
		h.Set("Content-Length", strconv.Itoa(len(rep.data)))
		w.WriteHeader(http.StatusOK)
		if r.Method == http.MethodHead {
			return
		}
		_, _ = w.Write(rep.data)
	})
}
