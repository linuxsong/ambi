package browser

import _ "embed"

// ExecutorJS holds the Worker-side ES module implementing the frozen 10-method
// WebGPU executor contract with lazy WebGL2 fallback.
//
//go:embed js/gpu_executor.mjs
var ExecutorJS string

// WebGL2ExecutorJS holds the lazily loaded Worker-side ES module implementing
// the WebGL2 fallback executor contract.
//
//go:embed js/webgl2_executor.mjs
var WebGL2ExecutorJS string
