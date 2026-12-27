//go:build js

package browser

import _ "embed"

// ExecutorJS is embedded only for js/wasm tests.
//
//go:embed js/gpu_executor.mjs
var ExecutorJS string

// WebGL2ExecutorJS is embedded only for js/wasm tests.
//
//go:embed js/webgl2_executor.mjs
var WebGL2ExecutorJS string

// WebGL2ShadersJS is embedded only for js/wasm tests.
//
//go:embed js/webgl2_shaders_gen.mjs
var WebGL2ShadersJS string
