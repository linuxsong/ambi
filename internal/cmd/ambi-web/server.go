package main

import (
	"errors"
	"fmt"
	"html"
	"net/http"
	"os"
	"path/filepath"

	"github.com/linuxsong/ambi/internal/gpu/browser"
	platweb "github.com/linuxsong/ambi/internal/platform/web"
)

// BundleFiles holds the eight zero-dependency static assets emitted by ambi-web.
type BundleFiles struct {
	IndexHTML        []byte
	HostJS           []byte
	WorkerJS         []byte
	GPUExecutorJS    []byte
	WebGL2ExecutorJS []byte
	WebGL2ShadersJS  []byte
	WasmExecJS       []byte
	AppWasm          []byte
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

// RenderIndexHTML builds the minimal HTML entrypoint loading ./host.mjs.
func RenderIndexHTML(title string) []byte {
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
// caller-supplied wasm_exec.js and compiled app.wasm bytes.
func AssembleBundle(title string, wasmExecJS, appWasm []byte) BundleFiles {
	return BundleFiles{
		IndexHTML:        RenderIndexHTML(title),
		HostJS:           []byte(platweb.HostJS),
		WorkerJS:         []byte(platweb.WorkerJS),
		GPUExecutorJS:    []byte(browser.ExecutorJS),
		WebGL2ExecutorJS: []byte(browser.WebGL2ExecutorJS),
		WebGL2ShadersJS:  []byte(browser.WebGL2ShadersJS),
		WasmExecJS:       wasmExecJS,
		AppWasm:          appWasm,
	}
}

// WriteBundle writes all eight static assets into dir.
func WriteBundle(dir string, files BundleFiles) error {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	entries := []struct {
		name string
		data []byte
	}{
		{"index.html", files.IndexHTML},
		{"host.mjs", files.HostJS},
		{"worker.mjs", files.WorkerJS},
		{"gpu_executor.mjs", files.GPUExecutorJS},
		{"webgl2_executor.mjs", files.WebGL2ExecutorJS},
		{"webgl2_shaders_gen.mjs", files.WebGL2ShadersJS},
		{"wasm_exec.js", files.WasmExecJS},
		{"app.wasm", files.AppWasm},
	}
	for _, e := range entries {
		if len(e.data) == 0 {
			return fmt.Errorf("ambi-web: empty bundle asset %s", e.name)
		}
		if err := os.WriteFile(filepath.Join(dir, e.name), e.data, 0o644); err != nil {
			return err
		}
	}
	return nil
}

// LoadBundle reads all eight static assets from dir.
func LoadBundle(dir string) (BundleFiles, error) {
	read := func(name string) ([]byte, error) {
		data, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			return nil, fmt.Errorf("ambi-web: read %s: %w", name, err)
		}
		if len(data) == 0 {
			return nil, fmt.Errorf("ambi-web: empty bundle asset %s", name)
		}
		return data, nil
	}
	indexHTML, err := read("index.html")
	if err != nil {
		return BundleFiles{}, err
	}
	hostJS, err := read("host.mjs")
	if err != nil {
		return BundleFiles{}, err
	}
	workerJS, err := read("worker.mjs")
	if err != nil {
		return BundleFiles{}, err
	}
	gpuJS, err := read("gpu_executor.mjs")
	if err != nil {
		return BundleFiles{}, err
	}
	webgl2ExecJS, err := read("webgl2_executor.mjs")
	if err != nil {
		return BundleFiles{}, err
	}
	webgl2ShadersJS, err := read("webgl2_shaders_gen.mjs")
	if err != nil {
		return BundleFiles{}, err
	}
	wasmExec, err := read("wasm_exec.js")
	if err != nil {
		return BundleFiles{}, err
	}
	appWasm, err := read("app.wasm")
	if err != nil {
		return BundleFiles{}, err
	}
	return BundleFiles{
		IndexHTML:        indexHTML,
		HostJS:           hostJS,
		WorkerJS:         workerJS,
		GPUExecutorJS:    gpuJS,
		WebGL2ExecutorJS: webgl2ExecJS,
		WebGL2ShadersJS:  webgl2ShadersJS,
		WasmExecJS:       wasmExec,
		AppWasm:          appWasm,
	}, nil
}

// NewHandler serves the eight static bundle assets with explicit Content-Type
// and Cache-Control: no-store headers, returning 404 for every other path.
func NewHandler(files BundleFiles) http.Handler {
	type route struct {
		contentType string
		data        []byte
	}
	routes := map[string]route{
		"/":                       {contentType: "text/html; charset=utf-8", data: files.IndexHTML},
		"/index.html":             {contentType: "text/html; charset=utf-8", data: files.IndexHTML},
		"/host.mjs":               {contentType: "text/javascript; charset=utf-8", data: files.HostJS},
		"/worker.mjs":             {contentType: "text/javascript; charset=utf-8", data: files.WorkerJS},
		"/gpu_executor.mjs":       {contentType: "text/javascript; charset=utf-8", data: files.GPUExecutorJS},
		"/webgl2_executor.mjs":    {contentType: "text/javascript; charset=utf-8", data: files.WebGL2ExecutorJS},
		"/webgl2_shaders_gen.mjs": {contentType: "text/javascript; charset=utf-8", data: files.WebGL2ShadersJS},
		"/wasm_exec.js":           {contentType: "text/javascript; charset=utf-8", data: files.WasmExecJS},
		"/app.wasm":               {contentType: "application/wasm", data: files.AppWasm},
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		item, ok := routes[r.URL.Path]
		if !ok {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", item.contentType)
		w.Header().Set("Cache-Control", "no-store")
		w.WriteHeader(http.StatusOK)
		if r.Method == http.MethodHead {
			return
		}
		_, _ = w.Write(item.data)
	})
}
