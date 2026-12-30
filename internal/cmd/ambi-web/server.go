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

	manifestFilename  = "bundle-manifest.json"
	contentHashHexLen = 16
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

	// AssetNames maps logical asset names (e.g. "app.wasm") to on-disk and URL
	// filenames (e.g. "app.<16hex>.wasm" in ModeProd). Missing entries default to
	// the logical name.
	AssetNames map[string]string
	Gzip       map[string][]byte
	Brotli     map[string][]byte
	Manifest   []byte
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
	File        string `json:"file,omitempty"`
	Hashed      bool   `json:"hashed,omitempty"`
	RawBytes    int    `json:"rawBytes"`
	GzipBytes   int    `json:"gzipBytes,omitempty"`
	BrotliBytes int    `json:"brotliBytes,omitempty"`
	SHA256      string `json:"sha256"`
}

type bundleManifest struct {
	Mode   BundleMode      `json:"mode"`
	Assets []manifestAsset `json:"assets"`
}

type bundleAssetsPayload struct {
	Worker         string             `json:"worker"`
	GPUExecutor    string             `json:"gpuExecutor"`
	WebGL2Executor string             `json:"webgl2Executor"`
	WebGL2Shaders  string             `json:"webgl2Shaders"`
	WasmExec       string             `json:"wasmExec"`
	AppWasm        string             `json:"appWasm"`
	Agent          *bundleAgentConfig `json:"agent,omitempty"`
}

func lookupAssetDef(logicalName string) (bundleAssetDef, bool) {
	for _, def := range bundleAssetDefs {
		if def.name == logicalName {
			return def, true
		}
	}
	return bundleAssetDef{}, false
}

func isLowerHex(s string) bool {
	if s == "" {
		return false
	}
	for i := range len(s) {
		ch := s[i]
		isDigit := ch >= '0' && ch <= '9'
		isHexLower := ch >= 'a' && ch <= 'f'
		if !isDigit && !isHexLower {
			return false
		}
	}
	return true
}

func splitAssetName(logicalName string) (stem, ext string) {
	dot := strings.LastIndexByte(logicalName, '.')
	if dot <= 0 {
		return logicalName, ""
	}
	return logicalName[:dot], logicalName[dot:]
}

func hashedFilenameFromSum(logicalName string, sum [sha256.Size]byte) string {
	if logicalName == "index.html" {
		return logicalName
	}
	stem, ext := splitAssetName(logicalName)
	return stem + "." + hex.EncodeToString(sum[:])[:contentHashHexLen] + ext
}

func isHashedAssetFilename(logicalName, filename string) bool {
	if logicalName == "index.html" {
		return false
	}
	stem, ext := splitAssetName(logicalName)
	prefix := stem + "."
	if len(filename) != len(prefix)+contentHashHexLen+len(ext) {
		return false
	}
	if !strings.HasPrefix(filename, prefix) || !strings.HasSuffix(filename, ext) {
		return false
	}
	hashPart := filename[len(prefix) : len(filename)-len(ext)]
	return isLowerHex(hashPart)
}

func isValidAssetFilename(logicalName, filename string) bool {
	return filename == logicalName || isHashedAssetFilename(logicalName, filename)
}

func isManagedBundleFilename(name string) bool {
	if name == manifestFilename {
		return true
	}
	base := name
	if trimmed, ok := strings.CutSuffix(base, ".gz"); ok {
		base = trimmed
	} else if trimmed, ok := strings.CutSuffix(base, ".br"); ok {
		base = trimmed
	}
	for _, def := range bundleAssetDefs {
		if isValidAssetFilename(def.name, base) {
			return true
		}
	}
	return false
}

func resolveAssetFilename(files BundleFiles, logicalName string) string {
	if name := files.AssetNames[logicalName]; name != "" {
		return name
	}
	return logicalName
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

// RenderIndexHTMLWithMode builds the minimal HTML entrypoint loading ./host.mjs
// with default logical asset names.
func RenderIndexHTMLWithMode(title string, mode BundleMode) []byte {
	return RenderIndexHTMLWithAssets(title, mode, nil)
}

// RenderIndexHTMLWithAssets builds the HTML entrypoint referencing assetNames
// (falling back to logical names). Production bundles with a content-hashed
// app.wasm emit a matching fetch preload hint and #ambi-bundle-assets map.
func RenderIndexHTMLWithAssets(title string, mode BundleMode, assetNames map[string]string) []byte {
	return renderIndexHTMLWithAgent(title, mode, assetNames, nil)
}

func renderIndexHTMLWithAgent(title string, mode BundleMode, assetNames map[string]string, agentCfg *bundleAgentConfig) []byte {
	if title == "" {
		title = "ambi"
	}
	if mode == ModeProd {
		agentCfg = nil
	}
	resolve := func(logical string) string {
		if n := assetNames[logical]; n != "" {
			return n
		}
		return logical
	}
	hostFile := resolve("host.mjs")
	appWasmFile := resolve("app.wasm")
	payload := bundleAssetsPayload{
		Worker:         "./" + resolve("worker.mjs"),
		GPUExecutor:    "./" + resolve("gpu_executor.mjs"),
		WebGL2Executor: "./" + resolve("webgl2_executor.mjs"),
		WebGL2Shaders:  "./" + resolve("webgl2_shaders_gen.mjs"),
		WasmExec:       "./" + resolve("wasm_exec.js"),
		AppWasm:        "./" + appWasmFile,
		Agent:          agentCfg,
	}
	assetsJSON, err := json.Marshal(payload)
	if err != nil {
		// bundleAssetsPayload contains only plain strings; Marshal cannot fail.
		panic(err)
	}
	preloadWasm := ""
	if mode == ModeProd && isHashedAssetFilename("app.wasm", appWasmFile) {
		// Omit crossorigin so the preload uses default no-cors/include semantics,
		// matching same-origin fetch() and avoiding WebKit 26.4 Origin-header mismatch double fetches.
		preloadWasm = fmt.Sprintf("\n<link rel=\"preload\" href=\"./%s\" as=\"fetch\">", html.EscapeString(appWasmFile))
	}
	escapedTitle := html.EscapeString(title)
	escapedHost := html.EscapeString(hostFile)
	doc := fmt.Sprintf(`<!doctype html>
<html lang="en">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<title>%s</title>
<link rel="modulepreload" href="./%s">%s
<script type="application/json" id="ambi-bundle-assets">%s</script>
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
<script type="module" src="./%s"></script>
</body>
</html>
`, escapedTitle, escapedHost, preloadWasm, string(assetsJSON), escapedHost)
	return []byte(doc)
}

// AssembleBundle constructs a BundleFiles from embedded JS modules plus
// caller-supplied wasm_exec.js and compiled app.wasm bytes in ModeDev.
func AssembleBundle(title string, wasmExecJS, appWasm []byte) BundleFiles {
	return AssembleBundleWithMode(title, ModeDev, wasmExecJS, appWasm)
}

// AssembleBundleWithMode constructs a BundleFiles for the given BundleMode.
func AssembleBundleWithMode(title string, mode BundleMode, wasmExecJS, appWasm []byte) BundleFiles {
	files := BundleFiles{
		HostJS:           []byte(platweb.HostJS),
		WorkerJS:         []byte(platweb.WorkerJS),
		GPUExecutorJS:    []byte(browser.ExecutorJS),
		WebGL2ExecutorJS: []byte(browser.WebGL2ExecutorJS),
		WebGL2ShadersJS:  []byte(browser.WebGL2ShadersJS),
		WasmExecJS:       wasmExecJS,
		AppWasm:          appWasm,
	}
	if mode == ModeProd {
		files.AssetNames = make(map[string]string, len(bundleAssetDefs))
		files.AssetNames["index.html"] = "index.html"
		for _, def := range bundleAssetDefs {
			if def.name == "index.html" {
				continue
			}
			sum := sha256.Sum256(def.get(&files))
			files.AssetNames[def.name] = hashedFilenameFromSum(def.name, sum)
		}
	}
	files.IndexHTML = RenderIndexHTMLWithAssets(title, mode, files.AssetNames)
	return files
}

func buildManifest(files BundleFiles, mode BundleMode) ([]byte, error) {
	assets := make([]manifestAsset, 0, len(bundleAssetDefs))
	for _, def := range bundleAssetDefs {
		raw := def.get(&files)
		actualName := resolveAssetFilename(files, def.name)
		sum := sha256.Sum256(raw)
		assets = append(assets, manifestAsset{
			Name:        def.name,
			File:        actualName,
			Hashed:      isHashedAssetFilename(def.name, actualName),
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

type bundleWritePlan struct {
	name string
	data []byte
}

func prepareBundleWritePlan(files BundleFiles) ([]bundleWritePlan, map[string]bool, error) {
	writes := make([]bundleWritePlan, 0, len(bundleAssetDefs)*3+1)
	desired := make(map[string]bool, len(bundleAssetDefs)*3+1)
	hasHashed := false

	for _, def := range bundleAssetDefs {
		raw := def.get(&files)
		if len(raw) == 0 {
			return nil, nil, fmt.Errorf("ambi-web: empty bundle asset %s", def.name)
		}
		actualName := resolveAssetFilename(files, def.name)
		if !isValidAssetFilename(def.name, actualName) {
			return nil, nil, fmt.Errorf("ambi-web: invalid bundle filename %q for %s", actualName, def.name)
		}
		if desired[actualName] {
			return nil, nil, fmt.Errorf("ambi-web: duplicate bundle filename %q", actualName)
		}
		if isHashedAssetFilename(def.name, actualName) {
			hasHashed = true
		}
		desired[actualName] = true
		writes = append(writes, bundleWritePlan{name: actualName, data: raw})
		if gz := files.Gzip[def.name]; len(gz) > 0 {
			gzName := actualName + ".gz"
			desired[gzName] = true
			writes = append(writes, bundleWritePlan{name: gzName, data: gz})
		}
		if br := files.Brotli[def.name]; len(br) > 0 {
			brName := actualName + ".br"
			desired[brName] = true
			writes = append(writes, bundleWritePlan{name: brName, data: br})
		}
	}
	if hasHashed && len(files.Manifest) == 0 {
		return nil, nil, errors.New("ambi-web: hashed bundle requires non-empty bundle-manifest.json")
	}
	if len(files.Manifest) > 0 {
		desired[manifestFilename] = true
		writes = append(writes, bundleWritePlan{name: manifestFilename, data: files.Manifest})
	}
	return writes, desired, nil
}

func cleanupStaleManagedFiles(dir string, desired map[string]bool) error {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || !isManagedBundleFilename(name) || desired[name] {
			continue
		}
		typ := entry.Type()
		// DirEntry.Type() == 0 covers regular files and DT_UNKNOWN; Lstat confirms the real mode.
		if typ == 0 {
			info, statErr := os.Lstat(filepath.Join(dir, name))
			if errors.Is(statErr, os.ErrNotExist) {
				continue
			}
			if statErr != nil {
				return statErr
			}
			typ = info.Mode()
		}
		if typ&os.ModeSymlink != 0 || !typ.IsRegular() {
			continue
		}
		if err := os.Remove(filepath.Join(dir, name)); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	return nil
}

// WriteBundle validates all assets before touching disk, writes the new asset
// set first, and then deletes stale managed regular files in dir (skipping
// directories, symlinks, and unmanaged files).
func WriteBundle(dir string, files BundleFiles) error {
	writes, desired, err := prepareBundleWritePlan(files)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	for _, item := range writes {
		info, statErr := os.Lstat(filepath.Join(dir, item.name))
		if errors.Is(statErr, os.ErrNotExist) {
			continue
		}
		if statErr != nil {
			return statErr
		}
		if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
			return fmt.Errorf("ambi-web: refusing to overwrite non-regular asset %s", item.name)
		}
	}
	for _, item := range writes {
		if err := os.WriteFile(filepath.Join(dir, item.name), item.data, 0o644); err != nil {
			return err
		}
	}
	return cleanupStaleManagedFiles(dir, desired)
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

func readSidecarChecked(dir, diskName string, expectedLen int, fromManifest bool) ([]byte, error) {
	if expectedLen < 0 {
		return nil, fmt.Errorf("ambi-web: negative sidecar size for %s", diskName)
	}
	data, err := readOptionalSidecar(dir, diskName)
	if err != nil {
		return nil, err
	}
	if fromManifest && expectedLen == 0 && len(data) > 0 {
		return nil, fmt.Errorf("ambi-web: unexpected sidecar %s not declared in manifest", diskName)
	}
	if expectedLen > 0 && len(data) == 0 {
		return nil, fmt.Errorf("ambi-web: missing sidecar %s declared in manifest", diskName)
	}
	if expectedLen > 0 && len(data) != expectedLen {
		return nil, fmt.Errorf("ambi-web: sidecar %s size=%d, manifest expects %d", diskName, len(data), expectedLen)
	}
	return data, nil
}

func readBundleSidecars(dir, logicalName, actualName string, gzLen, brLen int, fromManifest bool, files *BundleFiles) error {
	gz, err := readSidecarChecked(dir, actualName+".gz", gzLen, fromManifest)
	if err != nil {
		return err
	}
	if len(gz) > 0 {
		if files.Gzip == nil {
			files.Gzip = make(map[string][]byte)
		}
		files.Gzip[logicalName] = gz
	}
	br, err := readSidecarChecked(dir, actualName+".br", brLen, fromManifest)
	if err != nil {
		return err
	}
	if len(br) > 0 {
		if files.Brotli == nil {
			files.Brotli = make(map[string][]byte)
		}
		files.Brotli[logicalName] = br
	}
	return nil
}

func validateManifestEntry(dir string, entry manifestAsset, seenLogical, seenFiles map[string]bool, files *BundleFiles) error {
	def, ok := lookupAssetDef(entry.Name)
	if !ok {
		return fmt.Errorf("ambi-web: unknown manifest asset %q", entry.Name)
	}
	if seenLogical[entry.Name] {
		return fmt.Errorf("ambi-web: duplicate manifest asset %q", entry.Name)
	}
	if !isValidAssetFilename(entry.Name, entry.File) {
		return fmt.Errorf("ambi-web: invalid manifest filename %q for %s", entry.File, entry.Name)
	}
	if seenFiles[entry.File] {
		return fmt.Errorf("ambi-web: duplicate manifest filename %q", entry.File)
	}
	wantHashed := isHashedAssetFilename(entry.Name, entry.File)
	if entry.Hashed != wantHashed {
		return fmt.Errorf("ambi-web: manifest hashed=%t mismatch for %s (%s)", entry.Hashed, entry.Name, entry.File)
	}
	raw, err := os.ReadFile(filepath.Join(dir, entry.File))
	if err != nil {
		return fmt.Errorf("ambi-web: read %s: %w", entry.File, err)
	}
	if len(raw) == 0 {
		return fmt.Errorf("ambi-web: empty bundle asset %s", entry.File)
	}
	if len(raw) != entry.RawBytes {
		return fmt.Errorf("ambi-web: asset %s size=%d, manifest expects %d", entry.File, len(raw), entry.RawBytes)
	}
	rawSum := sha256.Sum256(raw)
	actualSHA := hex.EncodeToString(rawSum[:])
	if entry.SHA256 != actualSHA {
		return fmt.Errorf("ambi-web: asset %s sha256=%s, manifest expects %s", entry.File, actualSHA, entry.SHA256)
	}
	if wantHashed && entry.File != hashedFilenameFromSum(entry.Name, rawSum) {
		return fmt.Errorf("ambi-web: hashed filename %s does not match content hash %s", entry.File, hashedFilenameFromSum(entry.Name, rawSum))
	}
	seenLogical[entry.Name] = true
	seenFiles[entry.File] = true
	def.set(files, raw)
	files.AssetNames[entry.Name] = entry.File
	return readBundleSidecars(dir, entry.Name, entry.File, entry.GzipBytes, entry.BrotliBytes, true, files)
}

func loadBundleFromManifest(dir string, manifestBytes []byte) (BundleFiles, error) {
	if len(manifestBytes) == 0 {
		return BundleFiles{}, errors.New("ambi-web: empty bundle-manifest.json")
	}
	var manifest bundleManifest
	if err := json.Unmarshal(manifestBytes, &manifest); err != nil {
		return BundleFiles{}, fmt.Errorf("ambi-web: parse %s: %w", manifestFilename, err)
	}
	if manifest.Mode != ModeProd {
		return BundleFiles{}, fmt.Errorf("ambi-web: unsupported manifest mode %q (expected prod)", manifest.Mode)
	}
	if len(manifest.Assets) != len(bundleAssetDefs) {
		return BundleFiles{}, fmt.Errorf("ambi-web: manifest lists %d assets, expected %d", len(manifest.Assets), len(bundleAssetDefs))
	}
	files := BundleFiles{
		AssetNames: make(map[string]string, len(bundleAssetDefs)),
		Manifest:   manifestBytes,
	}
	seenLogical := make(map[string]bool, len(bundleAssetDefs))
	seenFiles := make(map[string]bool, len(bundleAssetDefs))
	for _, entry := range manifest.Assets {
		if err := validateManifestEntry(dir, entry, seenLogical, seenFiles, &files); err != nil {
			return BundleFiles{}, err
		}
	}
	return files, nil
}

func loadUnmanifestedBundle(dir string) (BundleFiles, error) {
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
		if err := readBundleSidecars(dir, def.name, def.name, 0, 0, false, &files); err != nil {
			return BundleFiles{}, err
		}
	}
	return files, nil
}

// LoadBundle loads all eight static assets and any present .gz/.br sidecars
// from dir. When bundle-manifest.json is present it is verified strictly and
// retained in BundleFiles.Manifest; only os.ErrNotExist falls back to fixed
// unhashed filenames.
func LoadBundle(dir string) (BundleFiles, error) {
	manifestBytes, err := os.ReadFile(filepath.Join(dir, manifestFilename))
	if errors.Is(err, os.ErrNotExist) {
		return loadUnmanifestedBundle(dir)
	}
	if err != nil {
		return BundleFiles{}, fmt.Errorf("ambi-web: read %s: %w", manifestFilename, err)
	}
	return loadBundleFromManifest(dir, manifestBytes)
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

func buildAssetRoute(def bundleAssetDef, files BundleFiles, mode BundleMode) (actualName string, route assetRoute) {
	raw := def.get(&files)
	actualName = resolveAssetFilename(files, def.name)
	rawSum := sha256.Sum256(raw)
	cc := "no-store"
	if mode == ModeProd {
		if def.name != "index.html" && actualName == hashedFilenameFromSum(def.name, rawSum) {
			cc = "public, max-age=31536000, immutable"
		} else {
			cc = "public, no-cache"
		}
	}

	route = assetRoute{
		contentType:  def.contentType,
		cacheControl: cc,
		identity: encodedRep{
			etag: `"` + hex.EncodeToString(rawSum[:]) + `"`,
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
	return actualName, route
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

// NewHandlerWithMode serves "/" and the eight static bundle assets resolved
// via resolveAssetFilename according to mode (bundle-manifest.json and all
// other paths, including stale unhashed prod names and /__ambi/agent/*, return 404).
func NewHandlerWithMode(files BundleFiles, mode BundleMode) http.Handler {
	return newHandlerWithRelay(files, mode, nil)
}

func newHandlerWithRelay(files BundleFiles, mode BundleMode, relay *agentRelay) http.Handler {
	if mode == ModeProd {
		relay = nil
	}
	routes := make(map[string]assetRoute, len(bundleAssetDefs)+1)
	for _, def := range bundleAssetDefs {
		effective := files
		if def.name == "index.html" && relay != nil {
			effective.IndexHTML = injectAgentConfigIntoIndexHTML(files.IndexHTML, relay.clientConfig())
		}
		actualName, rt := buildAssetRoute(def, effective, mode)
		routes["/"+actualName] = rt
		if def.name == "index.html" {
			routes["/"] = rt
		}
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if serveAgentRoutes(relay, w, r) {
			return
		}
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
